// Package antigravity integrates Antigravity's native conversation store.
package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	antigravitycatalog "github.com/ocman/ocman/internal/platforms/antigravity/catalog"
	antigravityhistory "github.com/ocman/ocman/internal/platforms/antigravity/history"
	"github.com/ocman/ocman/internal/platforms/provider"
	log "github.com/sirupsen/logrus"
)

const ID = "antigravity"

// Platform separates retained history from the managed execution runtime.
type Platform struct {
	external    *antigravityhistory.Index
	acpExternal *acpexec.HistoryReader
	owned       *antigravityhistory.Index
	runtime     *runtime
	catalog     antigravitycatalog.ModelCatalog

	// bindingWarned holds sessions whose unreadable binding was logged,
	// until it reads again, so list refreshes don't repeat the warning.
	bindingMu     sync.Mutex
	bindingWarned map[string]struct{}
}

// maxBindingWarned bounds bindingWarned; past it, warnings may repeat.
const maxBindingWarned = 1024

var (
	_ platforms.Integration                = (*Platform)(nil)
	_ platforms.HistoryReader              = (*Platform)(nil)
	_ platforms.HistoryStateBinder         = (*Platform)(nil)
	_ platforms.LifecycleReader            = (*Platform)(nil)
	_ platforms.SessionAccessReader        = (*Platform)(nil)
	_ platforms.LiveDirectoryCatalogReader = (*Platform)(nil)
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
	return &Platform{external: index}, nil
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
func (p *Platform) Capabilities() platforms.Capabilities {
	if p.runtime == nil {
		return platforms.Capabilities{}
	}
	return platforms.Capabilities{Composer: true, Abort: true, RespondPermission: true,
		RespondQuestion: true, Events: true, PermissionRules: true, ExactPatterns: true, PushPrompts: true,
		ModelCatalog: true, AutoApprove: true, Handoff: directTextHandoff()}
}

// directTextHandoff delivers a switch brief as one prompt: Antigravity has no
// prompt queue to hold the switch and cannot restart an interrupted turn.
func directTextHandoff() platforms.HandoffCapabilities {
	h := platforms.TextHandoff(false, 64000)
	h.QueueSwitch = false
	return h
}

func (p *Platform) LiveDirectoryCatalog(ctx context.Context, _ platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, error) {
	if p.runtime == nil {
		return &platforms.DirectoryCatalog{
			Models:   &platforms.SessionModelsResponse{Models: []platforms.SessionModel{}},
			Agents:   []platforms.AgentCatalogEntry{},
			Commands: []platforms.SlashCommandEntry{},
		}, nil
	}
	return p.catalog.DirectoryCatalog(ctx, p.runtime.cli)
}

func (p *Platform) Sessions(ctx context.Context, dir string, since int64) ([]db.Session, error) {
	// This is the runtime inventory. Retained sessions come from HistoryInventory.
	if a := p.serving(); a != nil {
		rows, err := a.RuntimeSessions(ctx)
		if err != nil {
			return nil, err
		}
		out := rows[:0]
		for _, row := range rows {
			if (dir == "" || dir == row.Directory) && row.TimeUpdated >= since {
				out = append(out, row)
			}
		}
		return out, nil
	}
	return nil, nil
}

func (p *Platform) SessionLifecycle(ctx context.Context, id string) (*platforms.SessionLifecycle, error) {
	if a := p.serving(); a != nil {
		life, err := a.SessionLifecycle(ctx, id)
		if err == nil {
			if life.Status == "" {
				life.Status = db.StatusDone
			}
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
		if !errors.Is(err, platforms.ErrNotFound) && !errors.Is(err, platforms.ErrPlatformUnreachable) &&
			!errors.Is(err, platforms.ErrUnsupported) {
			return nil, err
		}
	}
	sendable, err := p.managed(id)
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
	life := &platforms.SessionLifecycle{ReadOnly: !sendable, Status: db.StatusDone}
	if last != nil {
		var data db.MessageData
		if err := json.Unmarshal(last.Data, &data); err != nil {
			return nil, err
		}
		life.LatestMessageID, life.LatestMessageCreated, life.LatestMessageRole = last.ID, last.TimeCreated, data.Role
	}
	return life, nil
}

func (p *Platform) LiveStatus(id string) *platforms.LiveState { return p.slot().LiveStatus(id) }
func (p *Platform) ListPermissions(ctx context.Context, id string) ([]platforms.LivePrompt, error) {
	return p.slot().ListPermissions(ctx, id)
}
func (p *Platform) ListQuestions(ctx context.Context, id string) ([]platforms.LivePrompt, error) {
	return p.slot().ListQuestions(ctx, id)
}
func (p *Platform) RefreshPermissions(ctx context.Context, id string) ([]platforms.LivePrompt, error) {
	return p.slot().RefreshPermissions(ctx, id)
}

func (p *Platform) ReplyOutcomes(ctx context.Context, id string) bool {
	if a := p.current(); a != nil {
		return a.ReplyOutcomes(ctx, id)
	}
	return false
}
func (p *Platform) SendMessage(ctx context.Context, req platforms.SendMessageRequest) error {
	managed, err := p.managed(req.SessionID)
	if err != nil {
		return err
	}
	if !managed {
		return platforms.ErrUnsupported
	}
	model, err := p.catalog.ResolveModel(ctx, p.runtime.cli, req.Model, req.Reasoning)
	if err != nil {
		return err
	}
	req.Model, req.Reasoning = model, ""
	return p.execute(ctx, func(a *provider.Adapter) error { return a.SendMessage(ctx, req) })
}

func (p *Platform) managed(id string) (bool, error) {
	if p.runtime == nil {
		return false, nil
	}
	return acpbackend.ManagedSession(p.runtime.stateDir, p.runtime.root, id)
}

func (p *Platform) HistoryCommitted(ctx context.Context, id string, snapshot *db.HistorySnapshot) error {
	if snapshot == nil {
		return nil
	}
	managed, err := p.managed(id)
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
	a := p.current()
	if a == nil || !a.SupportsHistoryConfirmation() {
		return nil
	}
	return a.ConfirmHistory(ctx, id, acpbackend.HistoryConfirmation(snapshot))
}
func (*Platform) ExecuteCommand(context.Context, platforms.ExecuteCommandRequest) error {
	return platforms.ErrUnsupported
}
func (*Platform) RunShell(context.Context, platforms.RunShellRequest) error {
	return platforms.ErrUnsupported
}
func (p *Platform) RespondPermission(ctx context.Context, req platforms.RespondPermissionRequest) error {
	if a := p.current(); a != nil {
		return a.RespondPermission(ctx, req)
	}
	return platforms.ErrNotFound
}
func (p *Platform) RespondQuestion(ctx context.Context, req platforms.RespondQuestionRequest) error {
	if a := p.current(); a != nil {
		return a.RespondQuestion(ctx, req)
	}
	return platforms.ErrNotFound
}
func (p *Platform) RejectQuestion(ctx context.Context, req platforms.RejectQuestionRequest) error {
	if a := p.current(); a != nil {
		return a.RejectQuestion(ctx, req)
	}
	return platforms.ErrNotFound
}
func (p *Platform) Abort(ctx context.Context, req platforms.AbortRequest) error {
	return p.slot().Abort(ctx, req)
}
func (*Platform) RenameSession(context.Context, platforms.RenameSessionRequest) error {
	return platforms.ErrUnsupported
}

func (p *Platform) SupportsSessionPermissionRules(nativeID string) bool {
	managed, err := p.managed(nativeID)
	p.logBindingError(nativeID, err)
	return err == nil && managed
}

func (p *Platform) PermissionRules(ctx context.Context, id string) ([]platforms.PermissionRule, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	managed, err := p.managed(id)
	if err != nil {
		return nil, err
	}
	if !managed {
		return nil, platforms.ErrUnsupported
	}
	return p.runtime.rules.ForSession(id), nil
}
func (p *Platform) SetPermissionRules(ctx context.Context, req platforms.SetPermissionRulesRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	managed, err := p.managed(req.SessionID)
	if err != nil {
		return err
	}
	if !managed || req.NativeMode != nil {
		return platforms.ErrUnsupported
	}
	return p.runtime.rules.SetForSession(req.SessionID, req.Rules)
}
func (*Platform) Compact(context.Context, platforms.CompactRequest) error {
	return platforms.ErrUnsupported
}
func (*Platform) ForkSession(context.Context, platforms.ForkSessionRequest) (*platforms.CreateSessionResponse, error) {
	return nil, platforms.ErrUnsupported
}
func (*Platform) MoveSession(context.Context, platforms.MoveSessionRequest) error {
	return platforms.ErrUnsupported
}
func (p *Platform) CreateSession(ctx context.Context, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
	if req.Creation != nil && p.runtime != nil {
		model, err := p.catalog.ResolveModel(ctx, p.runtime.cli, req.Creation.Model, req.Creation.Reasoning)
		if err != nil {
			return nil, errors.Join(platforms.ErrCreationRejected, err)
		}
		creation := *req.Creation
		creation.Model, creation.Reasoning = model, ""
		req.Creation = &creation
	}
	var response *platforms.CreateSessionResponse
	err := p.execute(ctx, func(a *provider.Adapter) error {
		var err error
		response, err = a.CreateSession(ctx, req)
		return err
	})
	return response, err
}

// EnrichStoredSessions overlays the current supervisor's state only for
// sessions Ocman created. A running supervisor cannot make an imported row
// writable. This read never starts or reattaches an agent.
func (p *Platform) EnrichStoredSessions(ctx context.Context, rows []db.Session, parents map[string]string) error {
	a := p.current()
	canStart := p.RuntimeAvailable()
	managed := make([]db.Session, 0, len(rows))
	indices := make([]int, 0, len(rows))
	for i, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		own, err := p.managed(row.ID)
		// One unreadable binding must not hide the other sessions.
		p.logBindingError(row.ID, err)
		if err != nil {
			continue
		}
		if own {
			indices = append(indices, i)
			managed = append(managed, row)
		}
	}
	if a != nil {
		if err := a.EnrichStoredSessions(ctx, managed, parents); err != nil {
			return err
		}
	}
	for i, index := range indices {
		// A send can relaunch the supervisor; the UI need not offer an
		// OpenCode-specific launch action before the first send after restart.
		managed[i].LiveConnection = managed[i].LiveConnection || canStart
		rows[index] = managed[i]
	}
	return nil
}

func (p *Platform) logBindingError(id string, err error) {
	if p.noteBindingError(id, err) {
		log.WithError(err).WithField("session_id", id).Warn("reading Antigravity session binding")
	}
}

// noteBindingError records id's binding read result and reports whether
// err is a new failure to log.
func (p *Platform) noteBindingError(id string, err error) bool {
	p.bindingMu.Lock()
	defer p.bindingMu.Unlock()
	if err == nil {
		delete(p.bindingWarned, id)
		return false
	}
	if _, ok := p.bindingWarned[id]; ok {
		return false
	}
	if p.bindingWarned == nil || len(p.bindingWarned) >= maxBindingWarned {
		p.bindingWarned = map[string]struct{}{}
	}
	p.bindingWarned[id] = struct{}{}
	return true
}
