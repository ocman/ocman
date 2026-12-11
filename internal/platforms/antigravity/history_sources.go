package antigravity

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/platforms/antigravity/history"
)

func (p *Platform) HistoryIdentity(ctx context.Context) (platforms.HistoryIdentity, error) {
	external, err := p.external.HistoryIdentity(ctx)
	if p.owned == nil || err != nil {
		return external, err
	}
	owned, err := p.owned.HistoryIdentity(ctx)
	if err != nil {
		return platforms.HistoryIdentity{}, err
	}
	// The key names only the private store, so moving the standalone store
	// keeps managed bindings. Sessions imported from the old standalone path
	// then leave the inventory and are retained as removed from the source.
	owned.SourceKey = fmt.Sprintf("antigravity-managed:%x", sha256.Sum256([]byte(owned.SourceKey)))
	return owned, nil
}

// inventory treats a store as empty only before it has recorded anything.
// A missing summary index beside transcripts or Ocman bindings is reported
// as unavailable, so ingestion never mistakes it for deleted sessions.
func inventory(ctx context.Context, i *antigravityhistory.Index, bound bool) ([]db.HistoryEntry, error) {
	identity, err := i.HistoryIdentity(ctx)
	if err != nil {
		return nil, err
	}
	if !bound {
		fresh, err := uninitialized(identity.SourceKey)
		if err != nil {
			return nil, fmt.Errorf("%w: inspecting Antigravity data directory: %w", platforms.ErrHistoryUnavailable, err)
		}
		if fresh {
			return nil, nil
		}
	}
	return i.HistoryInventory(ctx)
}

func uninitialized(root string) (bool, error) {
	for _, name := range []string{"conversation_summaries.db", "brain"} {
		if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return true, nil
}

// hasBindings reports whether Ocman has allocated a session in its store.
func (r *runtime) hasBindings() (bool, error) {
	entries, err := os.ReadDir(filepath.Join(r.stateDir, fmt.Sprintf("managed-%x", sha256.Sum256([]byte(r.root)))))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%w: reading Antigravity session bindings: %w", platforms.ErrHistoryUnavailable, err)
	}
	for _, entry := range entries {
		// The supervisor's lock and temporary files exist before any session.
		if id, ok := strings.CutSuffix(entry.Name(), ".json"); ok && entry.Type().IsRegular() && uuid.Validate(id) == nil {
			return true, nil
		}
	}
	return false, nil
}

// externalInventory records that the standalone store held history. Once
// recorded, a missing or emptied store may be unmounted, so it is reported
// as unavailable instead of deleting every session imported from it. Running
// agy again recreates the store, which is then authoritative. The record is
// kept under both the configured path and its resolved target: a symlink
// retargeted after an unmount still finds the first, and a new alias of the
// same emptied mountpoint still finds the second.
func (r *runtime) externalInventory(ctx context.Context, i *antigravityhistory.Index, acpReader *acpexec.HistoryReader) ([]db.HistoryEntry, error) {
	identity, err := i.HistoryIdentity(ctx)
	if err != nil {
		return nil, err
	}
	markers := []string{r.seenMarker(r.standalone), r.seenMarker(identity.SourceKey)}
	fresh, err := uninitialized(identity.SourceKey)
	if err != nil {
		return nil, fmt.Errorf("%w: inspecting Antigravity data directory: %w", platforms.ErrHistoryUnavailable, err)
	}
	if fresh {
		for _, marker := range markers {
			if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("%w: Antigravity data directory %s is missing its history", platforms.ErrHistoryUnavailable, identity.SourceKey)
			}
		}
		return nil, nil
	}
	for _, marker := range markers {
		if err := writeMarker(marker); err != nil {
			return nil, fmt.Errorf("%w: recording Antigravity data directory: %w", platforms.ErrHistoryUnavailable, err)
		}
	}
	if acpReader != nil {
		entries, err := acpReader.HistoryInventory(ctx)
		if err == nil {
			if err := r.markACPSeen(identity.SourceKey); err != nil {
				return nil, fmt.Errorf("%w: recording Antigravity ACP history source: %w", platforms.ErrHistoryUnavailable, err)
			}
			return entries, nil
		}
		if !r.canFallbackToNative(identity.SourceKey, err) {
			return nil, err
		}
	} else if r.hasACPSeen(identity.SourceKey) {
		return nil, fmt.Errorf("%w: Antigravity ACP reader is unavailable for previously ACP-imported history", platforms.ErrHistoryUnavailable)
	}
	return i.HistoryInventory(ctx)
}

func (r *runtime) seenMarker(path string) string {
	return filepath.Join(r.stateDir, fmt.Sprintf("standalone-%x.seen", sha256.Sum256([]byte(path))))
}

func (r *runtime) acpMarker(path string) string {
	return filepath.Join(r.stateDir, fmt.Sprintf("standalone-acp-%x.seen", sha256.Sum256([]byte(path))))
}

func (r *runtime) hasACPSeen(resolved string) bool {
	if r == nil {
		return false
	}
	for _, marker := range []string{r.acpMarker(r.standalone), r.acpMarker(resolved)} {
		if _, err := os.Lstat(marker); err == nil {
			return true
		}
	}
	return false
}

func (r *runtime) markACPSeen(resolved string) error {
	if r == nil {
		return nil
	}
	for _, marker := range []string{r.acpMarker(r.standalone), r.acpMarker(resolved)} {
		if err := writeMarker(marker); err != nil {
			return err
		}
	}
	return nil
}

// canFallbackToNative reports whether an ACP error may safely fall back to
// native SQLite/JSONL reads. Once ACP has committed history for a store,
// falling back to partial native writes would duplicate rows under native IDs.
func (r *runtime) canFallbackToNative(resolved string, err error) bool {
	if r.hasACPSeen(resolved) {
		return false
	}
	return errors.Is(err, platforms.ErrUnsupported) || errors.Is(err, acpexec.ErrHistoryStart)
}

func writeMarker(path string) error {
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (p *Platform) HistoryInventory(ctx context.Context) ([]db.HistoryEntry, error) {
	if p.owned == nil {
		return p.external.HistoryInventory(ctx)
	}
	bound, err := p.runtime.hasBindings()
	if err != nil {
		return nil, err
	}
	local, err := inventory(ctx, p.owned, bound)
	if err != nil {
		return nil, err
	}
	external, err := p.runtime.externalInventory(ctx, p.external, p.acpExternal)
	if err != nil {
		return nil, err
	}
	// An explicitly opened copy in the standalone store never supersedes
	// the supervisor's own session with that ID.
	seen := make(map[string]bool, len(local))
	for _, entry := range local {
		seen[entry.ID] = true
	}
	external = slices.DeleteFunc(external, func(entry db.HistoryEntry) bool { return seen[entry.ID] })
	return append(local, external...), nil
}

func (p *Platform) source(id string) (*antigravityhistory.Index, error) {
	managed, err := p.managed(id)
	if err != nil {
		return nil, err
	}
	if managed {
		return p.owned, nil
	}
	return p.external, nil
}

func (p *Platform) SessionIdentityMetadata(ctx context.Context, id string) (*db.Session, error) {
	index, err := p.source(id)
	if err != nil {
		return nil, err
	}
	return index.SessionIdentityMetadata(ctx, id)
}

func (p *Platform) HistorySnapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	managed, err := p.managed(id)
	if err != nil {
		return nil, err
	}
	if managed {
		return p.owned.HistorySnapshot(ctx, id)
	}
	resolved := ""
	if identity, err := p.external.HistoryIdentity(ctx); err == nil {
		resolved = identity.SourceKey
	}
	if p.acpExternal != nil {
		snap, err := p.acpExternal.HistorySnapshot(ctx, id)
		if err == nil {
			if p.runtime != nil && resolved != "" {
				_ = p.runtime.markACPSeen(resolved)
			}
			enrichWithNativeMetadata(ctx, p.external, id, snap)
			return snap, nil
		}
		if p.runtime == nil || !p.runtime.canFallbackToNative(resolved, err) {
			return nil, err
		}
	} else if p.runtime != nil && resolved != "" && p.runtime.hasACPSeen(resolved) {
		return nil, fmt.Errorf("%w: Antigravity ACP reader is unavailable for previously ACP-imported history", platforms.ErrHistoryUnavailable)
	}
	return p.external.HistorySnapshot(ctx, id)
}

// enrichWithNativeMetadata preserves authoritative fields from Antigravity's
// native store (ParentID, LastUserPromptAt, earliest transcript creation time,
// and fallback Title) that ACP's SessionInfo does not carry.
func enrichWithNativeMetadata(ctx context.Context, index *antigravityhistory.Index, id string, snap *db.HistorySnapshot) {
	if index == nil || snap == nil {
		return
	}
	if firstAt, err := index.FirstStepTime(ctx, id); err == nil && firstAt > 0 {
		if snap.Session.TimeCreated == 0 || firstAt < snap.Session.TimeCreated {
			snap.Session.TimeCreated = firstAt
		}
	}
	native, err := index.SessionIdentityMetadata(ctx, id)
	if err != nil || native == nil {
		return
	}
	if snap.Session.ParentID == "" && native.ParentID != "" {
		snap.Session.ParentID = native.ParentID
	}
	if snap.Session.LastUserPromptAt == 0 && native.LastUserPromptAt != 0 {
		snap.Session.LastUserPromptAt = native.LastUserPromptAt
	}
	if snap.Session.Title == "" && native.Title != "" {
		snap.Session.Title = native.Title
	}
	if native.LastUserPromptAt != 0 && (snap.Session.TimeCreated == 0 || native.LastUserPromptAt < snap.Session.TimeCreated) {
		snap.Session.TimeCreated = native.LastUserPromptAt
	}
	if native.TimeUpdated != 0 && (snap.Session.TimeCreated == 0 || native.TimeUpdated < snap.Session.TimeCreated) {
		snap.Session.TimeCreated = native.TimeUpdated
	}
}
