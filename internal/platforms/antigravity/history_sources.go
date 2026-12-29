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
	"github.com/ocman/ocman/internal/platforms/antigravity/backend"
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

// privateStoreFresh distinguishes a new store from an unavailable one, even
// after restart or when the store has never held an execution binding. Keep
// the marker in owner state so it is available before ingestion binds its store.
func (r *runtime) privateStoreFresh(ctx context.Context) (bool, error) {
	key := fmt.Sprintf("antigravity-private-seen/%x", sha256.Sum256([]byte(r.root)))
	checkErr := func(err error) error {
		return fmt.Errorf("%w: inspecting private Antigravity history: %w", platforms.ErrHistoryUnavailable, err)
	}
	fresh, err := uninitialized(r.root)
	if err != nil {
		return false, checkErr(err)
	}
	_, seen, err := r.state.GetSetting(ctx, key)
	if err != nil {
		return false, checkErr(err)
	}
	if !fresh {
		if !seen {
			if err := r.state.SetSetting(ctx, key, "1"); err != nil {
				return false, checkErr(err)
			}
		}
		return false, nil
	}
	if !seen {
		seen, err = r.hasBindings()
		if err != nil {
			return false, checkErr(err)
		}
	}
	if seen {
		return false, fmt.Errorf("%w: private Antigravity store is missing its history", platforms.ErrHistoryUnavailable)
	}
	return true, nil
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

// externalInventory records in SQLite that the standalone store held history.
// Once recorded, a missing or emptied store may be unmounted, so it is reported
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
	if fresh, err := r.externalStoreFresh(ctx, identity); fresh || err != nil {
		return nil, err
	}
	if acpReader != nil {
		entries, err := acpReader.HistoryInventory(ctx)
		if err == nil {
			return entries, nil
		}
		if !r.canFallbackToNative(ctx, identity.SourceKey, err) {
			return nil, err
		}
	} else if r.hasACPSeen(ctx, identity.SourceKey) {
		return nil, fmt.Errorf("%w: Antigravity ACP reader is unavailable for previously ACP-imported history", platforms.ErrHistoryUnavailable)
	}
	return i.HistoryInventory(ctx)
}

// externalStoreFresh distinguishes a standalone store that was never used from
// one that is unavailable, and records that it was used.
func (r *runtime) externalStoreFresh(ctx context.Context, identity platforms.HistoryIdentity) (bool, error) {
	keys := []string{standaloneSeenKey(r.standalone), standaloneSeenKey(identity.SourceKey)}
	fresh, err := uninitialized(identity.SourceKey)
	if err != nil {
		return false, fmt.Errorf("%w: inspecting Antigravity data directory: %w", platforms.ErrHistoryUnavailable, err)
	}
	if fresh {
		for _, key := range keys {
			seen, err := r.hasBookkeeping(ctx, key)
			if err != nil {
				return false, fmt.Errorf("%w: reading Antigravity history state: %w", platforms.ErrHistoryUnavailable, err)
			}
			if seen {
				return false, fmt.Errorf("%w: Antigravity data directory %s is missing its history", platforms.ErrHistoryUnavailable, identity.SourceKey)
			}
		}
		return true, nil
	}
	for _, key := range keys {
		if err := r.setBookkeeping(ctx, key, "1"); err != nil {
			return false, fmt.Errorf("%w: recording Antigravity data directory: %w", platforms.ErrHistoryUnavailable, err)
		}
	}
	return false, nil
}

func standaloneSeenKey(path string) string {
	return fmt.Sprintf("antigravity-standalone-seen/%x", sha256.Sum256([]byte(path)))
}

func acpCommittedKey(path string) string {
	return fmt.Sprintf("antigravity-acp-committed/%x", sha256.Sum256([]byte(path)))
}

func (r *runtime) boundHistoryState() platforms.HistoryStateStore {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.historyState
}

func (r *runtime) hasBookkeeping(ctx context.Context, key string) (bool, error) {
	if store := r.boundHistoryState(); store != nil {
		val, err := store.Get(ctx, key)
		return val != "", err
	}
	if r == nil || r.state == nil {
		return false, nil
	}
	val, ok, err := r.state.GetSetting(ctx, key)
	return ok && val != "", err
}

func (r *runtime) setBookkeeping(ctx context.Context, key, val string) error {
	if store := r.boundHistoryState(); store != nil {
		return store.Set(ctx, key, val)
	}
	if r == nil || r.state == nil {
		return nil
	}
	return r.state.SetSetting(ctx, key, val)
}

func (r *runtime) hasACPSeen(ctx context.Context, resolved string) bool {
	if r == nil {
		return false
	}
	for _, key := range []string{acpCommittedKey(r.standalone), acpCommittedKey(resolved)} {
		if seen, err := r.hasBookkeeping(ctx, key); err == nil && seen {
			return true
		}
	}
	return false
}

func (r *runtime) markACPSeen(ctx context.Context, resolved string) error {
	if r == nil {
		return nil
	}
	for _, key := range []string{acpCommittedKey(r.standalone), acpCommittedKey(resolved)} {
		if err := r.setBookkeeping(ctx, key, "1"); err != nil {
			return err
		}
	}
	return nil
}

// canFallbackToNative reports whether an ACP error may safely fall back to
// native SQLite/JSONL reads. Once ACP has committed history for a store,
// falling back to partial native writes would duplicate rows under native IDs.
func (r *runtime) canFallbackToNative(ctx context.Context, resolved string, err error) bool {
	if r.hasACPSeen(ctx, resolved) {
		return false
	}
	return errors.Is(err, platforms.ErrUnsupported) || errors.Is(err, acpexec.ErrHistoryStart)
}

func (p *Platform) HistoryInventory(ctx context.Context) ([]db.HistoryEntry, error) {
	if p.owned == nil {
		return p.external.HistoryInventory(ctx)
	}
	fresh, err := p.runtime.privateStoreFresh(ctx)
	if err != nil {
		return nil, err
	}
	var local []db.HistoryEntry
	if !fresh {
		local, err = p.owned.HistoryInventory(ctx)
		if err != nil {
			return nil, err
		}
		for i := range local {
			local[i].Version += backend.PromptImagesVersion(p.runtime.stateDir, p.runtime.root, local[i].ID)
		}
	}
	external, err := p.runtime.externalInventory(ctx, p.external, p.acpExternal)
	if err != nil {
		if len(local) > 0 && errors.Is(err, platforms.ErrHistoryUnavailable) {
			return local, &platforms.HistoryDeferred{Count: 1, Err: err}
		}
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

// historyIndex follows the same private-store precedence as HistoryInventory.
// Execution bindings grant write access; the private index can also contain
// read-only history without a binding.
func (p *Platform) historyIndex(ctx context.Context, id string, managed bool) (*antigravityhistory.Index, error) {
	if managed {
		return p.owned, nil
	}
	if p.owned != nil {
		fresh, err := p.runtime.privateStoreFresh(ctx)
		if err != nil {
			return nil, err
		}
		if !fresh {
			_, err := p.owned.SessionIdentityMetadata(ctx, id)
			if err == nil {
				return p.owned, nil
			}
			if !errors.Is(err, platforms.ErrNotFound) {
				return nil, err
			}
		}
	}
	return p.external, nil
}

func (p *Platform) SessionIdentityMetadata(ctx context.Context, id string) (*db.Session, error) {
	managed, err := p.managed(id)
	if err != nil {
		return nil, err
	}
	index, err := p.historyIndex(ctx, id, managed)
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
	index, err := p.historyIndex(ctx, id, managed)
	if err != nil {
		return nil, err
	}
	if index == p.owned {
		snap, err := index.HistorySnapshot(ctx, id)
		if err != nil {
			return nil, err
		}
		return backend.MergePromptImages(p.runtime.stateDir, p.runtime.root, id, snap)
	}
	resolved := ""
	if identity, err := p.external.HistoryIdentity(ctx); err == nil {
		resolved = identity.SourceKey
	}
	if p.acpExternal != nil {
		snap, err := p.acpExternal.HistorySnapshot(ctx, id)
		if err == nil {
			if p.runtime != nil && resolved != "" && len(snap.Messages) > 0 {
				snap.SourceState = map[string]string{
					acpCommittedKey(p.runtime.standalone): "1",
					acpCommittedKey(resolved):             "1",
				}
			}
			if err := enrichWithNativeMetadata(ctx, p.external, id, snap); err != nil {
				return nil, err
			}
			return snap, nil
		}
		if p.runtime == nil || !p.runtime.canFallbackToNative(ctx, resolved, err) {
			return nil, err
		}
	} else if p.runtime != nil && resolved != "" && p.runtime.hasACPSeen(ctx, resolved) {
		return nil, fmt.Errorf("%w: Antigravity ACP reader is unavailable for previously ACP-imported history", platforms.ErrHistoryUnavailable)
	}
	return p.external.HistorySnapshot(ctx, id)
}

// enrichWithNativeMetadata preserves authoritative fields from Antigravity's
// native store (ParentID, LastUserPromptAt, earliest transcript creation time,
// and fallback Title) that ACP's SessionInfo does not carry. It fails only when
// the index is being written: the version does not cover the index, so a
// snapshot imported without these fields would not be read again.
func enrichWithNativeMetadata(ctx context.Context, index *antigravityhistory.Index, id string, snap *db.HistorySnapshot) error {
	if index == nil || snap == nil {
		return nil
	}
	if firstAt, err := index.FirstStepTime(ctx, id); err == nil && firstAt > 0 {
		snap.Session.TimeCreated = firstAt
		snap.EstimatedCreatedAt = false
	}
	native, err := index.SessionIdentityMetadata(ctx, id)
	if errors.Is(err, db.ErrHistoryChanged) {
		return err
	}
	if err != nil || native == nil {
		return nil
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
	if !snap.EstimatedCreatedAt {
		return nil // the first step's own time, unlike the index dates, is stable
	}
	if native.LastUserPromptAt != 0 && (snap.Session.TimeCreated == 0 || native.LastUserPromptAt < snap.Session.TimeCreated) {
		snap.Session.TimeCreated = native.LastUserPromptAt
	}
	if native.TimeUpdated != 0 && (snap.Session.TimeCreated == 0 || native.TimeUpdated < snap.Session.TimeCreated) {
		snap.Session.TimeCreated = native.TimeUpdated
	}
	return nil
}
