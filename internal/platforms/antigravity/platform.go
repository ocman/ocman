// Package antigravity integrates Antigravity's native conversation store.
package antigravity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpexecution "github.com/ocman/ocman/internal/platforms/acp/execution"
	antigravitycatalog "github.com/ocman/ocman/internal/platforms/antigravity/catalog"
	antigravityhistory "github.com/ocman/ocman/internal/platforms/antigravity/history"
)

const ID = "antigravity"

// Platform separates retained history from the managed execution runtime.
type Platform struct {
	*acpexecution.Runtime // nil for read-only history
	external              *antigravityhistory.Index
	acpExternal           *acpexec.HistoryReader
	owned                 *antigravityhistory.Index
	runtime               *runtime
	catalog               *antigravitycatalog.ModelCatalog
}

var (
	_ platforms.Integration                = (*Platform)(nil)
	_ platforms.HistoryReader              = (*Platform)(nil)
	_ platforms.HistoryStateBinder         = (*Platform)(nil)
	_ platforms.LifecycleReader            = (*Platform)(nil)
	_ platforms.SessionAccessReader        = (*Platform)(nil)
	_ platforms.LiveDirectoryCatalogReader = (*Platform)(nil)
	_ platforms.CachedSessionObserver      = (*Platform)(nil)
	_ platforms.CachedSessionAvailability  = (*Platform)(nil)
	_ platforms.ReloadIdleReader           = (*Platform)(nil)
)

func (p *Platform) BindHistoryState(store platforms.HistoryStateStore) {
	if p.runtime == nil {
		return
	}
	p.runtime.mu.Lock()
	p.runtime.historyState = store
	p.runtime.mu.Unlock()
}

func New(root string) (*Platform, error) {
	index, err := antigravityhistory.NewIndex(root)
	if err != nil {
		return nil, err
	}
	return &Platform{external: index, catalog: new(antigravitycatalog.ModelCatalog)}, nil
}

func DefaultDataDir() string {
	if root := os.Getenv("OCMAN_ANTIGRAVITY_DATA_DIR"); root != "" {
		return root
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

func (*Platform) ID() platforms.ID    { return ID }
func (*Platform) DisplayName() string { return platforms.DisplayName(ID) }
func (p *Platform) Available(context.Context) bool {
	return p.RuntimeAvailable() || p.external.Available()
}
func (p *Platform) SessionLifecycle(ctx context.Context, id string) (*platforms.SessionLifecycle, error) {
	life, err := p.LiveLifecycle(ctx, id)
	if err != nil {
		return nil, err
	}
	if life != nil {
		if life.LatestMessageID == "" {
			if last, lerr := p.owned.LatestMessage(ctx, id); lerr == nil && last != nil {
				var data db.MessageData
				if json.Unmarshal(last.Data, &data) == nil {
					life.LatestMessageID, life.LatestMessageCreated, life.LatestMessageRole = last.ID, last.TimeCreated, data.Role
				}
			}
		}
		return life, nil
	}
	sendable, err := p.Managed(id)
	if err != nil {
		return nil, err
	}
	index, err := p.historyIndex(ctx, id, sendable)
	if err != nil {
		return nil, err
	}
	last, err := index.LatestMessage(ctx, id)
	if err != nil {
		return nil, err
	}
	life = &platforms.SessionLifecycle{ReadOnly: !sendable, Status: db.StatusDone}
	if last != nil {
		var data db.MessageData
		if err := json.Unmarshal(last.Data, &data); err != nil {
			return nil, err
		}
		life.LatestMessageID, life.LatestMessageCreated, life.LatestMessageRole = last.ID, last.TimeCreated, data.Role
	}
	return life, nil
}

func (p *Platform) HistoryCommitted(ctx context.Context, id string, snapshot *db.HistorySnapshot) error {
	if snapshot == nil {
		return nil
	}
	managed, err := p.Managed(id)
	if err != nil {
		return err
	}
	if !managed {
		if p.runtime != nil && p.runtime.boundHistoryState() == nil && strings.HasPrefix(snapshot.Version, "acp:") && len(snapshot.Messages) > 0 {
			if identity, idErr := p.external.HistoryIdentity(ctx); idErr == nil {
				if err := p.runtime.markACPSeen(ctx, identity.SourceKey); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return p.ConfirmHistory(ctx, id, snapshot)
}
