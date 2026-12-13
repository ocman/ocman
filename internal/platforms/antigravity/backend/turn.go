package backend

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

type turn struct {
	ctx          context.Context // owns interaction callbacks, not the ACP prompt request
	cancel       context.CancelFunc
	returned     chan struct{}
	returnMu     sync.Mutex // fences a forced close against Prompt settlement
	content      sync.Mutex // serializes chunks with replacement by committed history
	interactions sync.Mutex // fences new asks against turn settlement
	aborting     bool       // guarded by session.op
	stuck        bool       // settlement escalated uncommitted, guarded by backend.mu
	baseline     baseline   // guarded by backend.mu once the turn is published
	prefix       string
	model        string
}

// maxRetainedTurns bounds the settled turns awaiting native history.
const maxRetainedTurns = 16

func (b *backend) retainedFull(s *session) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(s.retained) >= maxRetainedTurns
}

// releaseExpired lets an expired head go without a receipt, for when
// ingestion has nothing new to confirm.
func (b *backend) releaseExpired(ctx context.Context, s *session) error {
	return b.reconcile(ctx, s, providerprotocol.HistoryConfirmation{})
}

// sweepRetained releases expired heads of idle sessions nobody acknowledges.
func (b *backend) sweepRetained(ctx context.Context) {
	b.mu.Lock()
	var expired []*session
	for _, s := range b.sessions {
		if len(s.retained) != 0 && time.Since(s.retained[0].settled) >= retainTimeout {
			expired = append(expired, s)
		}
	}
	b.mu.Unlock()
	for _, s := range expired {
		if err := b.releaseExpired(ctx, s); err != nil {
			slog.Error("Releasing expired Antigravity turns", "native_session_id", s.id, "error", err)
		}
	}
}

func (b *backend) sweepRetainedEvery(ctx context.Context, period time.Duration) {
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.sweepRetained(ctx)
		}
	}
}

func (b *backend) send(ctx context.Context, s *session, req platforms.SendMessageRequest) error {
	if req.Delivery != "" || len(req.Images) != 0 || strings.HasPrefix(strings.TrimSpace(req.Message), "!") {
		return platforms.ErrUnsupported
	}
	if strings.TrimSpace(req.Message) == "" {
		return badRequest("prompt is required")
	}
	if len(req.Message) > maxTextBytes {
		return badRequest("prompt exceeds Antigravity's streaming limit")
	}
	for !s.op.TryLock() {
		b.mu.Lock()
		reaping := s.reaping
		b.mu.Unlock()
		if reaping == nil {
			return platforms.ErrBusy
		}
		select {
		case <-reaping:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer s.op.Unlock()
	if b.sup.Active(s.id) {
		b.mu.Lock()
		stuck := s.turn != nil && s.turn.stuck
		b.mu.Unlock()
		if stuck {
			// Refusals use 409: the provider adapter turns it into a busy error
			// that keeps this message, where other statuses become a generic 502.
			return providersupervisor.WithStatus(http.StatusConflict, errors.New("ocman cannot persist the previous Antigravity turn's settlement yet; retry shortly"))
		}
		return platforms.ErrBusy
	}
	if b.retainedFull(s) {
		// Ingestion may have stopped confirming; let expired turns go.
		if err := b.releaseExpired(ctx, s); err != nil {
			return err
		}
	}
	if b.retainedFull(s) {
		return providersupervisor.WithStatus(http.StatusConflict, errors.New("native Antigravity history has not caught up with earlier turns"))
	}
	model := normalizeModel(req.Model)
	if model == "" {
		model = s.defaultModel
	}
	model, err := b.catalog.ResolveModel(ctx, b.opts.CLI, model, req.Reasoning)
	if err != nil {
		return err
	}
	t := &turn{returned: make(chan struct{}), prefix: "agy-live-" + uuid.NewString(), model: model}
	// Refuse here a prompt publishUser would refuse after admission.
	prompt := messageView{id: t.prefix + ":user", role: "user", text: req.Message, created: time.Now().UnixMilli()}
	b.mu.Lock()
	fits := b.fitsLocked(s, t, prompt.cost(s))
	b.mu.Unlock()
	if !fits {
		return providersupervisor.WithStatus(http.StatusConflict, errors.New("this prompt would exceed the snapshot limit while earlier Antigravity turns await native history; retry once history catches up"))
	}
	c, err := b.ensureClient(ctx, s)
	if err != nil {
		return err
	}
	// An unknown baseline is not an empty history. Admit such a turn only
	// behind a known one: a retained turn hands over its native end when
	// released, and otherwise the latest native message is the anchor.
	t.baseline = b.historyBaseline(ctx, s)
	if err := ctx.Err(); err != nil {
		return err
	}
	if !t.baseline.known {
		b.mu.Lock()
		anchored := len(s.retained) != 0 || s.latest.native
		b.mu.Unlock()
		if !anchored {
			return providersupervisor.WithStatus(http.StatusConflict, errors.New("native Antigravity history is temporarily unreadable; retry shortly"))
		}
	}
	t.ctx, t.cancel = context.WithCancel(b.ctx)
	if err := b.sup.BeginTurn(s.id, func() {
		b.mu.Lock()
		s.turn, s.status, s.view = t, db.StatusBusy, nil
		s.freshUntil = time.Time{}
		s.updated = time.Now().UnixMilli()
		// With nothing retained, the latest native message ends the transcript
		// this turn follows, even when it could not be read.
		if !t.baseline.known && len(s.retained) == 0 && s.latest.native {
			t.baseline = baseline{after: s.latest.id, known: true}
		}
		b.mu.Unlock()
	}); err != nil {
		t.cancel()
		return providersupervisor.WithStatus(http.StatusConflict, err)
	}
	b.mu.Lock()
	needModel := t.model != "" && s.activeModel != t.model
	if needModel {
		// Invalidate before mutating so an uncertain/failed acknowledgment
		// never leaves a stale model cached.
		s.activeModel = ""
	}
	b.mu.Unlock()
	if needModel {
		if err := configureModel(ctx, c, s.id, t.model); err != nil {
			// Discard the child whose model state is now uncertain so a later
			// model-less send never reuses an unacknowledged override.
			b.mu.Lock()
			if s.client == c {
				s.client = nil
				s.activeModel = ""
			}
			b.mu.Unlock()
			_ = c.Close()
			t.cancel()
			t.returnMu.Lock()
			close(t.returned)
			t.returnMu.Unlock()
			if b.ctx.Err() == nil {
				b.work.Add(1)
				go func() {
					defer b.work.Done()
					events := append(b.retractedView(s, t), statusEvent(s.id, db.StatusError), event("session.idle", map[string]any{"sessionID": s.id}))
					b.publishSettlement(s, t, events, func() {
						b.mu.Lock()
						s.status, s.turn, s.view = db.StatusError, nil, nil
						s.receipt = providerprotocol.HistoryConfirmation{}
						b.mu.Unlock()
					})
				}()
			}
			return err
		}
		b.mu.Lock()
		if s.client == c {
			s.activeModel = t.model
		}
		b.mu.Unlock()
	}
	b.work.Add(1) // the send handler holds a worker reference until return
	go func() {
		defer b.work.Done()
		b.run(c, s, t, req.Message)
	}()
	return nil
}

func (b *backend) run(c *acpexec.Client, s *session, t *turn, text string) {
	defer t.cancel()
	var response acp.PromptResponse
	err := b.publishUser(s, t, text)
	sent := err == nil && t.ctx.Err() == nil
	if sent {
		response, err = c.Prompt(b.ctx, acp.PromptRequest{SessionId: acp.SessionId(s.id), Prompt: []acp.ContentBlock{
			{Text: &acp.ContentBlockText{Type: "text", Text: text}},
		}})
	}
	interrupted := t.ctx.Err() != nil || response.StopReason == acp.StopReasonCancelled
	t.content.Lock()
	t.returnMu.Lock()
	close(t.returned)
	t.returnMu.Unlock()
	t.content.Unlock()
	if b.ctx.Err() != nil {
		return
	}
	if !b.finishInteractions(t) {
		return
	}
	status := db.StatusDone
	switch {
	case interrupted:
		status = db.StatusInterrupted
	case err != nil:
		status = db.StatusError
		// RPC errors may include prompt text in their data.
		slog.Warn("Antigravity prompt failed", "native_session_id", s.id, "error_type", errorType(err))
	}
	// A prompt never sent cannot reach native history, so nothing is retained.
	var events []providerprotocol.Event
	var view []messageView
	if sent {
		events, view = b.settledView(s, t, response.StopReason, status != db.StatusDone)
	} else {
		events = b.retractedView(s, t)
	}
	events = append(events, statusEvent(s.id, status), event("session.idle", map[string]any{"sessionID": s.id}))
	b.publishSettlement(s, t, events, func() {
		b.mu.Lock()
		s.status, s.turn, s.view = status, nil, view
		s.fresh = false
		if len(view) != 0 {
			s.latest = view[len(view)-1]
			// Keep the chain unbroken: a confirmed turn after a retained one
			// still anchors the turns that follow it.
			if len(s.retained) != 0 || !matchesReceipt(view, s.receipt) {
				s.retained = append(s.retained, settledTurn{prefix: t.prefix, baseline: t.baseline, view: view,
					unfinished: status != db.StatusDone, settled: time.Now()})
			}
		}
		s.view = nil
		s.receipt = providerprotocol.HistoryConfirmation{}
		b.mu.Unlock()
	})
}

// publishSettlement commits a settled turn's events, then applies idle. Events
// commit one by one, so a failed attempt is retried from the first event the
// spool did not take; the turn stays busy until its idle edge is durable.
func (b *backend) publishSettlement(s *session, t *turn, events []providerprotocol.Event, idle func()) {
	retry := b.retrier(s.id, "turn settlement")
	for {
		committed := 0
		s.ack.Lock()
		owned, err := b.sup.PublishIf(func() bool {
			b.mu.Lock()
			defer b.mu.Unlock()
			return s.turn == t
		}, func(e providerprotocol.Event) {
			committed++
			if e.Type == "session.idle" {
				idle()
			}
		}, events...)
		s.ack.Unlock()
		events = events[committed:]
		if err == nil || !owned || !retry.failed(err) {
			return
		}
	}
}

func errorType(err error) string {
	var rpc *acp.RequestError
	if errors.As(err, &rpc) {
		return "ACP request rejected"
	}
	return "transport or event recording failure"
}

func (b *backend) abort(ctx context.Context, s *session) error {
	for !s.op.TryLock() {
		b.mu.Lock()
		reaping := s.reaping
		b.mu.Unlock()
		if reaping == nil {
			return platforms.ErrBusy
		}
		select {
		case <-reaping:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer s.op.Unlock()
	b.mu.Lock()
	t := s.turn
	b.mu.Unlock()
	if t == nil || t.aborting {
		return nil
	}
	select {
	case <-t.returned:
		return nil
	default:
	}
	t.aborting = true
	t.cancel()
	c := s.client
	// A cancellation notification does not prove that the agent stopped.
	// If it never answers, close this session's child before allowing resume.
	b.work.Add(1)
	go func() {
		defer b.work.Done()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-t.returned:
			return
		case <-b.ctx.Done():
			return
		case <-timer.C:
		}
		t.returnMu.Lock()
		defer t.returnMu.Unlock()
		select {
		case <-t.returned:
			return
		default:
			_ = c.Close()
		}
	}()
	return c.Cancel(ctx, acp.SessionId(s.id))
}

type retryPolicy struct{ base, max, escalate time.Duration }

// settleRetry paces retries of settlement the spool did not commit.
var settleRetry = retryPolicy{base: 200 * time.Millisecond, max: 30 * time.Second, escalate: time.Minute}

// retrier paces retries of one settlement with exponential backoff. It logs
// the first failure and the escalation, and once failure outlasts the policy,
// surfaces a session error instead of publishing a false idle. The spool may
// refuse that event too, so escalation also marks the turn stuck in memory
// for sends to report.
type retrier struct {
	b                *backend
	session, what    string
	delay            time.Duration
	started          time.Time
	logged, surfaced bool
}

func (b *backend) retrier(session, what string) *retrier {
	return &retrier{b: b, session: session, what: what}
}

// failed records a failed attempt and waits before the next one. It reports
// false when the backend is stopping.
func (r *retrier) failed(err error) bool {
	if r.started.IsZero() {
		r.started, r.delay = time.Now(), settleRetry.base
		slog.Warn("Persisting Antigravity "+r.what+" failed; retrying", "native_session_id", r.session, "error", err)
	}
	if time.Since(r.started) >= settleRetry.escalate {
		if !r.logged {
			r.logged = true
			r.b.markStuck(r.session)
			slog.Error("Persisting Antigravity "+r.what+" keeps failing", "native_session_id", r.session, "error", err)
		}
		if !r.surfaced {
			r.surfaced = r.b.sup.Publish(event("session.error", map[string]any{"sessionID": r.session, "error": map[string]any{
				"name": "UnknownError", "data": map[string]any{"message": "Ocman cannot persist this Antigravity " + r.what + "; it keeps retrying."},
			}}), nil) == nil
		}
	}
	timer := time.NewTimer(r.delay)
	defer timer.Stop()
	r.delay = min(2*r.delay, settleRetry.max)
	select {
	case <-timer.C:
		return true
	case <-r.b.ctx.Done():
		return false
	}
}

// markStuck flags the session's turn as unable to persist its settlement, so
// sends explain why they must retry. Status stays busy: the turn still owns
// the session until its settlement commits, and reload and detach must stay
// fenced. The failure reaches the UI through the escalated session error and,
// since the spool may refuse that too, through stuckNotice.
func (b *backend) markStuck(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.sessions[id]; s != nil && s.turn != nil {
		s.turn.stuck = true
	}
}

const stuckMessage = "Ocman cannot persist this Antigravity turn's settlement; it keeps retrying."

// stuckNotice describes a stuck settlement for snapshots and inventory without
// a spool write. It goes with the turn once settlement commits. Callers hold
// b.mu.
func (s *session) stuckNotice() *db.SessionNotice {
	if s.turn == nil || !s.turn.stuck {
		return nil
	}
	return &db.SessionNotice{Kind: "retry", Message: stuckMessage}
}
