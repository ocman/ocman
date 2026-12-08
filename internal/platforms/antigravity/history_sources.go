package antigravity

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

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

func inventory(ctx context.Context, i *antigravityhistory.Index) ([]db.HistoryEntry, error) {
	identity, err := i.HistoryIdentity(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(identity.SourceKey, "conversation_summaries.db")); errors.Is(err, os.ErrNotExist) {
		// A data directory may not have had its first native session yet.
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return i.HistoryInventory(ctx)
}

func (p *Platform) HistoryInventory(ctx context.Context) ([]db.HistoryEntry, error) {
	if p.owned == nil {
		return p.external.HistoryInventory(ctx)
	}
	local, err := inventory(ctx, p.owned)
	if err != nil {
		return nil, err
	}
	external, err := inventory(ctx, p.external)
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
