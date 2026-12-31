package acpexecution

import (
	"context"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	"github.com/ocman/ocman/internal/platforms/provider"
	log "github.com/sirupsen/logrus"
)

// Capabilities are the features the shared backend serves.
func (r *Runtime) Capabilities() platforms.Capabilities {
	if r == nil {
		return platforms.Capabilities{}
	}
	return platforms.Capabilities{Composer: true, Abort: true, RespondPermission: true,
		RespondQuestion: true, Events: true, PermissionRules: true, ExactPatterns: true, PushPrompts: true,
		ModelCatalog: true, AutoApprove: true, Handoff: directTextHandoff()}
}

// directTextHandoff delivers a switch brief as one prompt: the backend has no
// prompt queue to hold the switch and cannot restart an interrupted turn.
func directTextHandoff() platforms.HandoffCapabilities {
	h := platforms.TextHandoff(false, 64000)
	h.QueueSwitch = false
	return h
}

func (r *Runtime) LiveDirectoryCatalog(ctx context.Context, _ platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, error) {
	if r == nil {
		return &platforms.DirectoryCatalog{
			Models:   &platforms.SessionModelsResponse{Models: []platforms.SessionModel{}},
			Agents:   []platforms.AgentCatalogEntry{},
			Commands: []platforms.SlashCommandEntry{},
		}, nil
	}
	return r.catalog.DirectoryCatalog(ctx, r.CLI)
}

// Sessions is the runtime inventory. Retained sessions come from HistoryInventory.
func (r *Runtime) Sessions(ctx context.Context, dir string, since int64) ([]db.Session, error) {
	a := r.Serving()
	if a == nil {
		return nil, nil
	}
	rows, err := a.RuntimeSessions(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(row db.Session) bool {
		return (dir != "" && dir != row.Directory) || row.TimeUpdated < since
	}), nil
}

// LiveLifecycle reads a session's lifecycle from the supervisor. It returns
// nil without an error when no supervisor knows the session.
func (r *Runtime) LiveLifecycle(ctx context.Context, id string) (*platforms.SessionLifecycle, error) {
	a := r.Serving()
	if a == nil {
		return nil, nil
	}
	life, err := a.SessionLifecycle(ctx, id)
	if err != nil {
		if errors.Is(err, platforms.ErrNotFound) || errors.Is(err, platforms.ErrPlatformUnreachable) ||
			errors.Is(err, platforms.ErrUnsupported) {
			return nil, nil
		}
		return nil, err
	}
	if life.Status == "" {
		life.Status = db.StatusDone
	}
	return life, nil
}

func (r *Runtime) LiveStatus(id string) *platforms.LiveState { return r.slot().LiveStatus(id) }
func (r *Runtime) ListPermissions(ctx context.Context, id string) ([]platforms.LivePrompt, error) {
	return r.slot().ListPermissions(ctx, id)
}
func (r *Runtime) ListQuestions(ctx context.Context, id string) ([]platforms.LivePrompt, error) {
	return r.slot().ListQuestions(ctx, id)
}
func (r *Runtime) RefreshPermissions(ctx context.Context, id string) ([]platforms.LivePrompt, error) {
	return r.slot().RefreshPermissions(ctx, id)
}

func (r *Runtime) ReplyOutcomes(ctx context.Context, id string) bool {
	if a := r.Current(); a != nil {
		return a.ReplyOutcomes(ctx, id)
	}
	return false
}

// Managed reports whether Ocman started or claimed the session.
func (r *Runtime) Managed(id string) (bool, error) {
	if r == nil {
		return false, nil
	}
	return acpbackend.ManagedSession(r.StateDir, r.Root, id)
}

// Writable reports whether the session accepts a turn: it is managed, or the
// next message can claim it. Nothing is claimed before that message, so reads
// and settings leave the session to the program that started it.
func (r *Runtime) Writable(id string) (bool, error) {
	managed, err := r.Managed(id)
	return err == nil && (managed || r.claimable(id)), err
}

func (r *Runtime) claimable(id string) bool {
	return r != nil && r.claimDirectory != nil && acpbackend.ValidID(id)
}

// ManagedSessions lists running supervisors' sessions, which carry the current
// state, followed by every managed session. It starts nothing.
func (r *Runtime) ManagedSessions(ctx context.Context) ([]db.Session, error) {
	bound, err := acpbackend.ManagedSessions(string(r.id), r.StateDir, r.Root)
	if err != nil {
		return nil, err
	}
	live, err := provider.SupervisorSessions(ctx, string(r.id), &r.Slot, r.Manager.State, r.Manager.Runtime)
	if err != nil {
		return nil, err
	}
	return slices.Concat(live, bound), nil
}

// ConfirmHistory tells the supervisor what ingestion stored for a managed
// session, so it can let go of the turn it still holds.
func (r *Runtime) ConfirmHistory(ctx context.Context, id string, snapshot *db.HistorySnapshot) error {
	a := r.Current()
	if a == nil || !a.SupportsHistoryConfirmation() {
		return nil
	}
	return a.ConfirmHistory(ctx, id, acpbackend.HistoryConfirmation(snapshot))
}

// SendMessage starts a turn. The first message to a session that was started
// elsewhere claims it: the supervisor records the session as managed once the
// agent has opened it.
func (r *Runtime) SendMessage(ctx context.Context, req platforms.SendMessageRequest) error {
	managed, err := r.Managed(req.SessionID)
	if err != nil {
		return err
	}
	if !managed && !r.claimable(req.SessionID) {
		return platforms.ErrUnsupported
	}
	if !managed && req.Automatic {
		return platforms.ErrUserMustContinue
	}
	model, err := r.catalog.ResolveModel(ctx, r.CLI, req.Model, req.Reasoning)
	if err != nil {
		return err
	}
	req.Model, req.Reasoning = model, ""
	if r.claimDirectory != nil {
		// Announced whatever the outcome, because a lost response can hide a
		// claim, and after every send, because that one can come too early.
		defer r.announceClaim()
	}
	if managed {
		return r.execute(ctx, func(a *provider.Adapter) error { return a.SendMessage(ctx, req) })
	}
	directory, err := r.claimDirectory(ctx, req.SessionID)
	if err != nil {
		return err
	}
	return r.execute(ctx, func(a *provider.Adapter) error { return a.ClaimSession(ctx, directory, req) })
}

// nextClaim is closed after the next send, which can claim a session.
func (r *Runtime) nextClaim() <-chan struct{} {
	if r == nil {
		return nil
	}
	r.claimMu.Lock()
	defer r.claimMu.Unlock()
	return r.claims
}

func (r *Runtime) announceClaim() {
	r.claimMu.Lock()
	defer r.claimMu.Unlock()
	close(r.claims)
	r.claims = make(chan struct{})
}

func (r *Runtime) CreateSession(ctx context.Context, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
	if req.Creation != nil && r != nil {
		model, err := r.catalog.ResolveModel(ctx, r.CLI, req.Creation.Model, req.Creation.Reasoning)
		if err != nil {
			return nil, errors.Join(platforms.ErrCreationRejected, err)
		}
		creation := *req.Creation
		creation.Model, creation.Reasoning = model, ""
		req.Creation = &creation
	}
	var response *platforms.CreateSessionResponse
	err := r.execute(ctx, func(a *provider.Adapter) error {
		var err error
		response, err = a.CreateSession(ctx, req)
		return err
	})
	return response, err
}

func (r *Runtime) RespondPermission(ctx context.Context, req platforms.RespondPermissionRequest) error {
	if a := r.Current(); a != nil {
		return a.RespondPermission(ctx, req)
	}
	return platforms.ErrNotFound
}
func (r *Runtime) RespondQuestion(ctx context.Context, req platforms.RespondQuestionRequest) error {
	if a := r.Current(); a != nil {
		return a.RespondQuestion(ctx, req)
	}
	return platforms.ErrNotFound
}
func (r *Runtime) RejectQuestion(ctx context.Context, req platforms.RejectQuestionRequest) error {
	if a := r.Current(); a != nil {
		return a.RejectQuestion(ctx, req)
	}
	return platforms.ErrNotFound
}
func (r *Runtime) Abort(ctx context.Context, req platforms.AbortRequest) error {
	return r.slot().Abort(ctx, req)
}

func (r *Runtime) SupportsSessionPermissionRules(nativeID string) bool {
	writable, err := r.Writable(nativeID)
	r.logBindingError(nativeID, err)
	return err == nil && writable
}

func (r *Runtime) PermissionRules(ctx context.Context, id string) ([]platforms.PermissionRule, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	writable, err := r.Writable(id)
	if err != nil {
		return nil, err
	}
	if !writable {
		return nil, platforms.ErrUnsupported
	}
	return r.rules.ForSession(id), nil
}
func (r *Runtime) SetPermissionRules(ctx context.Context, req platforms.SetPermissionRulesRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	writable, err := r.Writable(req.SessionID)
	if err != nil {
		return err
	}
	if !writable || req.NativeMode != nil {
		return platforms.ErrUnsupported
	}
	return r.rules.SetForSession(req.SessionID, req.Rules)
}

func (*Runtime) ExecuteCommand(context.Context, platforms.ExecuteCommandRequest) error {
	return platforms.ErrUnsupported
}
func (*Runtime) RunShell(context.Context, platforms.RunShellRequest) error {
	return platforms.ErrUnsupported
}
func (*Runtime) RenameSession(context.Context, platforms.RenameSessionRequest) error {
	return platforms.ErrUnsupported
}
func (*Runtime) Compact(context.Context, platforms.CompactRequest) error {
	return platforms.ErrUnsupported
}
func (*Runtime) ForkSession(context.Context, platforms.ForkSessionRequest) (*platforms.CreateSessionResponse, error) {
	return nil, platforms.ErrUnsupported
}
func (*Runtime) MoveSession(context.Context, platforms.MoveSessionRequest) error {
	return platforms.ErrUnsupported
}

// EnrichStoredSessions overlays the current supervisor's state only for
// writable sessions. A running supervisor cannot make a read-only row
// writable. This read never starts or reattaches an agent.
func (r *Runtime) EnrichStoredSessions(ctx context.Context, rows []db.Session, parents map[string]string) error {
	a := r.Current()
	canStart := r.RuntimeAvailable()
	managed := make([]db.Session, 0, len(rows))
	indices := make([]int, 0, len(rows))
	for i, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		own, err := r.Writable(row.ID)
		// One unreadable binding must not hide the other sessions.
		r.logBindingError(row.ID, err)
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

func (r *Runtime) logBindingError(id string, err error) {
	if r.noteBindingError(id, err) {
		log.WithError(err).WithField("session_id", id).Warnf("reading %s session binding", r.name)
	}
}

// noteBindingError records id's binding read result and reports whether
// err is a new failure to log.
func (r *Runtime) noteBindingError(id string, err error) bool {
	if r == nil {
		return false
	}
	r.bindingMu.Lock()
	defer r.bindingMu.Unlock()
	if err == nil {
		delete(r.bindingWarned, id)
		return false
	}
	if _, ok := r.bindingWarned[id]; ok {
		return false
	}
	if r.bindingWarned == nil || len(r.bindingWarned) >= maxBindingWarned {
		r.bindingWarned = map[string]struct{}{}
	}
	r.bindingWarned[id] = struct{}{}
	return true
}

// eventEnsureTimeout bounds a stream-triggered supervisor handoff, which
// includes the launch's wait for the new supervisor's socket.
const eventEnsureTimeout = 30 * time.Second

// ProxyEvents streams a managed session from its supervisor, attaching or
// relaunching it as a send would. For a session started elsewhere the stream
// stays open without platform events, so the owner's history notifications
// still reach viewers, and it launches no supervisor. Once a message claims the
// session, the same stream carries its events.
func (r *Runtime) ProxyEvents(ctx context.Context, id string, w io.Writer, flush func()) error {
	for {
		claimed := r.nextClaim() // taken first, so no claim is missed
		managed, err := r.Managed(id)
		if err != nil {
			return err
		}
		if managed {
			break
		}
		select {
		case <-claimed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	a, err := r.EventAdapter(ctx)
	if err != nil {
		return err
	}
	return a.ProxyEvents(ctx, id, w, flush)
}

// EventAdapter re-probes through the serialized ensure, so a stream never
// keeps retrying the socket of a supervisor that exited. While an ensure
// drains the old supervisor, that supervisor still serves events.
func (r *Runtime) EventAdapter(ctx context.Context) (*provider.Adapter, error) {
	if r == nil {
		return nil, platforms.ErrPlatformUnreachable
	}
	select {
	case r.ensureSem <- struct{}{}:
	default:
		if a := r.Current(); a != nil {
			return a, nil
		}
		if err := r.LockEnsure(ctx); err != nil {
			return nil, err
		}
	}
	defer r.UnlockEnsure()
	if !r.RuntimeAvailable() {
		if a := r.Current(); a != nil {
			return a, nil
		}
		return nil, platforms.ErrPlatformUnreachable
	}
	// A launch hands the supervisor to the runtime manager. Finish that
	// handoff even if the viewer leaves, but not past runtime shutdown.
	handoff, cancel := context.WithTimeout(context.WithoutCancel(ctx), eventEnsureTimeout)
	defer cancel()
	defer context.AfterFunc(r.ctx, cancel)()
	_, a, err := r.ensureLocked(handoff)
	if err == nil {
		err = ctx.Err()
	}
	return a, err
}

// SessionAccess matches EnrichStoredSessions: only writable sessions accept
// turns, and only while a supervisor is attached or can be launched.
func (r *Runtime) SessionAccess(_ context.Context, id string) (platforms.SessionAccess, error) {
	writable, err := r.Writable(id)
	r.logBindingError(id, err)
	switch {
	case err != nil:
		return platforms.SessionUnavailable, err
	case !writable:
		return platforms.SessionReadOnly, nil
	case r.Current() != nil || r.RuntimeAvailable():
		return platforms.SessionWritable, nil
	}
	return platforms.SessionUnavailable, nil
}
