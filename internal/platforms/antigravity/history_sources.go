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
	owned.SourceKey = fmt.Sprintf("antigravity-stores:%x", sha256.Sum256([]byte(owned.SourceKey+"\x00"+external.SourceKey)))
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
	external, err := inventory(ctx, p.external, false)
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
	index, err := p.source(id)
	if err != nil {
		return nil, err
	}
	return index.HistorySnapshot(ctx, id)
}
