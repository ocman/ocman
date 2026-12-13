package owned

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	log "github.com/sirupsen/logrus"
)

var (
	_ platforms.HistoryReader      = (*Adapter)(nil)
	_ platforms.HistoryStateBinder = (*Adapter)(nil)
)

func (a *Adapter) BindHistoryState(store platforms.HistoryStateStore) {
	if binder, ok := a.native.(platforms.HistoryStateBinder); ok {
		binder.BindHistoryState(store)
	}
}

func (a *Adapter) HistoryIdentity(ctx context.Context) (platforms.HistoryIdentity, error) {
	if err := a.checkSource(ctx); err != nil {
		return platforms.HistoryIdentity{}, err
	}
	return a.source, nil
}

// historyIdentity can allocate a metadata-only identity for retained or deleted
// source records without requiring the session to appear in a browsing list.
// Reservations still fence discovery until their native result is known.
func (a *Adapter) historyIdentity(ctx context.Context, nativeID string) (sessioncatalog.Session, error) {
	if nativeID == "" {
		return sessioncatalog.Session{}, sessioncatalog.ErrInvalid
	}
	if err := a.checkSource(ctx); err != nil {
		return sessioncatalog.Session{}, err
	}
	row, err := a.store.FindBinding(ctx, a.binding(nativeID))
	return a.boundHistoryIdentity(ctx, nativeID, row, err)
}

// historyIdentities resolves many native IDs with one catalogue query; only
// unbound IDs take the per-session discovery path. It
// returns the resolved identities by native ID and the number deferred while
// their creation is in progress. Callers skip hidden identities and check the
// source before reading the native IDs and again after resolving them.
func (a *Adapter) historyIdentities(ctx context.Context, nativeIDs []string) (map[string]sessioncatalog.Session, int, error) {
	if slices.Contains(nativeIDs, "") {
		return nil, 0, sessioncatalog.ErrInvalid
	}
	bound, err := a.store.FindBindings(ctx, a.catalogSource(), nativeIDs)
	if err != nil {
		return nil, 0, err
	}
	out := make(map[string]sessioncatalog.Session, len(nativeIDs))
	deferred := 0
	for _, nativeID := range nativeIDs {
		row, ok := bound[nativeID]
		var lookup error
		if !ok {
			lookup = sessioncatalog.ErrNotFound
		}
		row, err := a.boundHistoryIdentity(ctx, nativeID, row, lookup)
		if errors.Is(err, sessioncatalog.ErrCreating) {
			deferred++
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		out[nativeID] = row
	}
	return out, deferred, nil
}

// boundHistoryIdentity completes a binding lookup. An unbound ID takes the
// discovery path; a bound one is usable once its creation has settled.
func (a *Adapter) boundHistoryIdentity(ctx context.Context, nativeID string, row sessioncatalog.Session, err error) (sessioncatalog.Session, error) {
	if errors.Is(err, sessioncatalog.ErrNotFound) {
		if _, err := a.store.Reconcile(ctx, a.catalogSource(), []sessioncatalog.NativeSession{{ID: nativeID}}); err != nil {
			return row, err
		}
		row, err = a.store.FindBinding(ctx, a.binding(nativeID))
		if errors.Is(err, sessioncatalog.ErrNotFound) {
			return a.resolveDeferredHistoryIdentity(ctx, nativeID)
		}
	}
	if err != nil {
		return row, err
	}
	return a.settledHistoryIdentity(ctx, row)
}

// settledHistoryIdentity defers only creations that may still complete. A
// failed creation is settled and hidden like a purged identity. A creation
// still configuring after configuringAbandonedAfter will not be completed by
// its creator, so it is recorded as failed rather than deferring every
// inventory forever; its native binding stays reserved.
func (a *Adapter) settledHistoryIdentity(ctx context.Context, row sessioncatalog.Session) (sessioncatalog.Session, error) {
	switch row.CreationState {
	case sessioncatalog.Ready, sessioncatalog.CreationFailed:
		return row, nil
	case sessioncatalog.Configuring:
		if a.clock().Sub(time.UnixMilli(row.UpdatedAt)) < configuringAbandonedAfter {
			return row, sessioncatalog.ErrCreating
		}
		failed, err := a.store.Fail(ctx, row.ID, abandonedConfiguringCause)
		if errors.Is(err, sessioncatalog.ErrTransition) {
			// Bound or failed concurrently: settle the current state instead.
			current, err := a.store.Get(ctx, row.ID)
			if err != nil || current.CreationState == sessioncatalog.Configuring {
				return row, errors.Join(sessioncatalog.ErrCreating, err)
			}
			return a.settledHistoryIdentity(ctx, current)
		}
		if err != nil {
			return row, err
		}
		log.WithFields(log.Fields{"session_id": row.ID, "platform": a.ID(), "origin": row.Origin}).
			Warn("session creation abandoned while configuring; recorded as failed")
		return failed, nil
	default:
		return row, sessioncatalog.ErrCreating
	}
}

// historyHidden reports identities that are not history: purged sessions and
// creations that failed after their native session was bound.
func historyHidden(row sessioncatalog.Session) bool {
	return row.Purged || row.CreationState == sessioncatalog.CreationFailed
}

func (a *Adapter) catalogSource() sessioncatalog.Source {
	return sessioncatalog.Source{OwnerID: a.owner, Platform: a.source.Platform, SourceKey: a.source.SourceKey}
}

func (a *Adapter) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

// A metadata-only discovery cannot distinguish an old external session from
// an in-flight create. Probe scalar metadata before deferring it so unrelated
// reservations do not indefinitely block complete-history analytics.
func (a *Adapter) resolveDeferredHistoryIdentity(ctx context.Context, nativeID string) (sessioncatalog.Session, error) {
	probe, ok := a.native.(platforms.SessionIdentityProbe)
	if !ok {
		return sessioncatalog.Session{}, sessioncatalog.ErrCreating
	}
	metadata, err := probe.SessionIdentityMetadata(ctx, nativeID)
	if errors.Is(err, platforms.ErrNotFound) {
		return sessioncatalog.Session{}, sessioncatalog.ErrCreating
	}
	if err != nil {
		return sessioncatalog.Session{}, err
	}
	if metadata == nil || metadata.ID != nativeID {
		return sessioncatalog.Session{}, sessioncatalog.ErrInvalid
	}
	if err := a.importRows(ctx, []db.Session{*metadata}); err != nil {
		return sessioncatalog.Session{}, err
	}
	row, err := a.store.FindBinding(ctx, a.binding(nativeID))
	if errors.Is(err, sessioncatalog.ErrNotFound) || err == nil && row.CreationState != sessioncatalog.Ready {
		return row, sessioncatalog.ErrCreating
	}
	return row, err
}

func (a *Adapter) HistorySessionExists(ctx context.Context, id string) (bool, error) {
	reader, ok := a.native.(platforms.HistoryPresenceReader)
	if !ok {
		return false, platforms.ErrUnsupported
	}
	nativeID, err := a.nativeID(ctx, id)
	if errors.Is(err, platforms.ErrNotFound) {
		// The catalog did not resolve this ID to an accessible native binding.
		// Only an inventory can confirm absence in canonical ID space.
		return false, platforms.ErrUnsupported
	}
	if err != nil {
		return false, err
	}
	exists, err := reader.HistorySessionExists(ctx, nativeID)
	if err != nil || exists {
		return exists, err
	}
	return false, a.checkSource(ctx)
}

func (a *Adapter) HistoryInventory(ctx context.Context) ([]db.HistoryEntry, error) {
	reader, ok := a.native.(platforms.HistoryReader)
	if !ok {
		return nil, platforms.ErrUnsupported
	}
	if err := a.checkSource(ctx); err != nil {
		return nil, err
	}
	rows, err := reader.HistoryInventory(ctx)
	return a.historyEntries(ctx, rows, err)
}

func (a *Adapter) historyEntries(ctx context.Context, rows []db.HistoryEntry, err error) ([]db.HistoryEntry, error) {
	var incomplete *platforms.HistoryDeferred
	if err != nil && !errors.As(err, &incomplete) {
		return nil, err
	}
	out := make([]db.HistoryEntry, 0, len(rows))
	deferred := 0
	if incomplete != nil {
		deferred = incomplete.Count
	}
	seen := make(map[string]bool, len(rows))
	nativeIDs := make([]string, 0, len(rows))
	for _, entry := range rows {
		if seen[entry.ID] {
			return nil, fmt.Errorf("duplicate native history identity: %w", sessioncatalog.ErrInvalid)
		}
		seen[entry.ID] = true
		nativeIDs = append(nativeIDs, entry.ID)
	}
	identities, creating, lookupErr := a.historyIdentities(ctx, nativeIDs)
	if lookupErr != nil {
		return nil, lookupErr
	}
	deferred += creating
	for _, entry := range rows {
		row, ok := identities[entry.ID]
		if !ok || historyHidden(row) {
			continue
		}
		entry.ID = row.ID
		out = append(out, entry)
	}
	if err := a.checkSource(ctx); err != nil {
		return nil, err
	}
	a.flushLifecycle(ctx)
	if deferred > 0 {
		return out, &platforms.HistoryDeferred{Count: deferred, Err: err}
	}
	return out, nil
}

func (a *Adapter) HistorySnapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	nativeID, err := a.nativeID(ctx, id)
	if err != nil {
		return nil, err
	}
	reader, ok := a.native.(platforms.HistoryReader)
	if !ok {
		return nil, platforms.ErrUnsupported
	}
	snapshot, err := reader.HistorySnapshot(ctx, nativeID)
	if err != nil {
		return nil, err
	}
	return a.historySnapshot(ctx, nativeID, snapshot)
}

func (a *Adapter) historySnapshot(ctx context.Context, nativeID string, snapshot *db.HistorySnapshot) (*db.HistorySnapshot, error) {
	if snapshot == nil || snapshot.Session.ID != nativeID {
		return nil, fmt.Errorf("native history snapshot identity mismatch: %w", sessioncatalog.ErrInvalid)
	}
	if err := a.importRows(ctx, []db.Session{snapshot.Session}); err != nil {
		return nil, err
	}
	row, err := a.session(ctx, snapshot.Session)
	if err != nil {
		return nil, err
	}
	out := *snapshot
	sourceChild := snapshot.Session.ParentID != ""
	if snapshot.SourceChild != nil {
		sourceChild = *snapshot.SourceChild
	}
	out.SourceChild = &sourceChild
	out.Session = row
	out.Messages = slices.Clone(snapshot.Messages)
	for i := range out.Messages {
		if out.Messages[i].SessionID != nativeID {
			return nil, fmt.Errorf("native history message identity mismatch: %w", sessioncatalog.ErrInvalid)
		}
		out.Messages[i].SessionID = row.ID
	}
	out.Parts = slices.Clone(snapshot.Parts)
	for i := range out.Parts {
		if out.Parts[i].SessionID != nativeID {
			return nil, fmt.Errorf("native history part identity mismatch: %w", sessioncatalog.ErrInvalid)
		}
		out.Parts[i].SessionID = row.ID
	}
	return &out, nil
}

// configuringAbandonedAfter bounds how long a creation may stay configuring.
// Configuration and application linkage take seconds; after a day no creator
// or keyed retry is still going to complete the binding.
const configuringAbandonedAfter = 24 * time.Hour

const abandonedConfiguringCause = "creation abandoned: configuration did not complete"
