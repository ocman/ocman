package owned

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ocman/ocman/internal/conversationread"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/statev2"
)

// Interactive reads (including both panels) should not spend the watcher's
// full read-your-writes budget waiting for ingestion to catch up.
const conversationReadWait = 500 * time.Millisecond

func (a *Adapter) waitStored(ctx context.Context, id string) bool {
	if a.historyWait == nil {
		return false
	}
	waitCtx, cancel := context.WithTimeout(ctx, platforms.StoredHistoryWait)
	defer cancel()
	return a.historyWait(waitCtx, id)
}

func (a *Adapter) readStoredConversation(ctx context.Context, id string, limit, offset int) (*statev2.Detail, error) {
	key, err := a.storedKey(ctx, id)
	if err != nil {
		return nil, err
	}
	page, err := a.history.ReadConversation(ctx, key, limit, offset)
	if errors.Is(err, statev2.ErrNotFound) {
		return nil, platforms.ErrHistoryUnavailable
	}
	if err != nil {
		return nil, err
	}
	// Metadata-only upgrades must not strand retained content whose source is gone.
	if !statev2.ReadableConversationFormat(page.Session.ReadFormat) {
		return nil, platforms.ErrHistoryUnavailable
	}
	return page, nil
}

func (a *Adapter) storedConversation(ctx context.Context, id string, limit, offset int) (*platforms.SessionDetail, error) {
	if limit < 0 || offset < 0 {
		return nil, fmt.Errorf("stored conversation paging must be nonnegative")
	}
	page, err := a.readStoredConversation(ctx, id, limit, offset)
	if errors.Is(err, platforms.ErrHistoryUnavailable) && a.waitStored(ctx, id) {
		page, err = a.readStoredConversation(ctx, id, limit, offset)
	} else if err == nil && offset == 0 && limit > 0 {
		page, err = a.refreshLatestConversation(ctx, page, limit)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	row, err := a.storedMetadata(ctx, id)
	if err != nil {
		return nil, err
	}
	row.Status = conversationread.InferredStatus(statev2.SessionSummary{Session: page.Session, Totals: page.ConversationTotals[id]})
	observations, err := a.conversationObservations(ctx)
	if err != nil {
		return nil, err
	}
	a.overlayStoredObservation(ctx, row, observations)
	if support, scoped := a.native.(platforms.SessionPermissionRulesSupport); scoped {
		native, ok := a.liveNative(ctx, id)
		allowed := ok && support.SupportsSessionPermissionRules(native)
		row.PermissionRules = &allowed
	}
	// Directory warnings are current observations, so only the live
	// physical source contributes them.
	directory := ""
	if identity, err := a.storedIdentity(ctx, id); err == nil && identity.SourceKey == a.source.SourceKey && a.unavailable == nil {
		directory = row.Directory
	}
	head := *a.storedConfig(directory)
	head.Session = row
	detail, err := conversationread.Convert(page, &head, string(a.ID()))
	if err != nil {
		return nil, err
	}
	if offset == 0 {
		detail.ReportedUsage, err = a.history.ReportedUsage(ctx, page.Session.InstanceID, page.Session.SessionID)
		if err != nil {
			return nil, err
		}
	}
	if identity, err := a.storedIdentity(ctx, id); err == nil {
		detail.Compactions, err = a.history.SessionCompactions(ctx, page.Session.InstanceID, identity.ID)
		if err != nil {
			return nil, err
		}
		source := sessioncatalog.Source{OwnerID: identity.OwnerID, Platform: identity.Platform, SourceKey: identity.SourceKey}
		if err := a.projectTaskParts(ctx, source, detail.Parts); err != nil {
			return nil, err
		}
	}
	for i := range detail.SessionTree {
		if detail.SessionTree[i].ID == id {
			detail.SessionTree[i] = *detail.Session
			continue
		}
		row, err := a.storedMetadata(ctx, detail.SessionTree[i].ID)
		if err != nil {
			return nil, err
		}
		detail.SessionTree[i].SourceChild = row.SourceChild
		detail.SessionTree[i].RoutineID = row.RoutineID
		detail.SessionTree[i].FactoryAttemptID = row.FactoryAttemptID
		a.overlayStoredObservation(ctx, &detail.SessionTree[i], observations)
	}
	return detail, nil
}

// Compare the cheap native sequence with the receipt from the same stored
// snapshot. A readable header alone does not mean history has caught up.
// Ingestion still owns the repair; browsing never reads native transcripts.
func (a *Adapter) refreshLatestConversation(ctx context.Context, page *statev2.Detail, limit int) (*statev2.Detail, error) {
	if a.historyRefresh == nil || a.unavailable != nil || page.Session.SourceDeleted {
		return page, nil
	}
	// Do not perform a source-wide inventory on the conversation read path.
	if _, ok := a.native.(platforms.HistorySequenceReader); !ok {
		return page, nil
	}
	readCtx, cancel := context.WithTimeout(ctx, conversationReadWait)
	defer cancel()
	id := page.Session.SessionID
	seq, found, err := a.HistorySequence(readCtx, id)
	if readCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil && page.TotalMessages == 0 {
		// The probe used the full budget. Queue repair without waiting again.
		if a.historyNotify != nil {
			a.historyNotify(id)
		}
		return nil, platforms.ErrHistorySyncing
	}
	if err != nil || !found || page.ReadyVersion == db.SequenceVersion(seq, true) {
		return page, nil
	}
	if err := a.refreshStored(readCtx, id); err == nil {
		return a.readStoredConversation(ctx, id, limit, 0)
	}
	if page.TotalMessages == 0 {
		return nil, platforms.ErrHistorySyncing
	}
	return page, nil
}

// The conversation already contains totals and hierarchy. Its header needs
// only identity metadata and memory-only observations, not another summary pass.
func (a *Adapter) overlayStoredObservation(ctx context.Context, row *db.Session, lookup func(string) *platforms.LiveState) {
	native, ok := a.liveNative(ctx, row.ID)
	if !ok {
		platforms.OverlaySessionObservation(row, nil, false)
		return
	}
	live := lookup(native)
	if live != nil {
		row.ResetsAt = live.ResetsAt
	}
	// Per-session access can distinguish launchable and read-only history
	// even before a supervisor attaches and populates its cache.
	connected := a.unavailable == nil
	if source, ok := a.native.(platforms.SessionAccessReader); ok && connected {
		access, err := source.SessionAccess(ctx, native)
		connected = err == nil && access == platforms.SessionWritable
		row.ReadOnly = err == nil && access == platforms.SessionReadOnly
	} else if source, ok := a.native.(platforms.CachedSessionAvailability); ok && connected {
		connected = source.CachedSessionAvailable()
	}
	platforms.OverlaySessionObservation(row, live, connected)
}
