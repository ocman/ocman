package acpbackend

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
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
	baseline     baseline   // guarded by backend.mu once the turn is published
	prefix       string
	model        string
	messages     int         // assistant messages started, guarded by backend.mu
	reasoned     string      // last native message that replaced live reasoning, guarded by backend.mu
	recheck      *time.Timer // pending confirmLater, guarded by backend.mu
	prompted     bool        // the prompt was sent, guarded by content; used only with Agent.Replay
	first        int         // stored index of the user message, with Agent.Replay
	failure      string      // Stored.FailureID before the turn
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
			slog.Error("Releasing expired agent turns", "platform", b.opts.Agent.ID, "native_session_id", s.id, "error", err)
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
	if req.Delivery != "" || strings.HasPrefix(strings.TrimSpace(req.Message), "!") {
		return platforms.ErrUnsupported
	}
	text, blocks, images, err := b.acpInput(req)
	if err != nil {
		return err
	}
	if len(text) > maxTextBytes {
		return badRequest(fmt.Sprintf("prompt exceeds %s's streaming limit", b.opts.Agent.Name))
	}
	if err := b.lockOp(ctx, s); err != nil {
		return err
	}
	defer b.unlockOp(s)
	if b.sup.Active(s.id) {
		return platforms.ErrBusy
	}
	// Refusals below use 409: the provider adapter turns it into a busy error
	// that keeps this message, where other statuses become a generic 502.
	if b.retainedFull(s) {
		// Ingestion may have stopped confirming; let expired turns go.
		if err := b.releaseExpired(ctx, s); err != nil {
			return err
		}
	}
	if b.retainedFull(s) {
		return providersupervisor.WithStatus(http.StatusConflict, fmt.Errorf("native %s history has not caught up with earlier turns", b.opts.Agent.Name))
	}
	chosen := acpexec.NormalizeModel(req.Model)
	model := cmp.Or(chosen, s.defaultModel)
	model, err = b.opts.Agent.Catalog.ResolveModel(ctx, b.opts.CLI, model, req.Reasoning)
	if err != nil {
		return err
	}
	b.mu.Lock()
	// The default is no choice for this message, nor is a reference without a model.
	mixed := s.modelMixed && (chosen == "" || model == "")
	b.mu.Unlock()
	if mixed {
		return refused("the last model change stopped halfway; choose a model for this message")
	}
	t := &turn{returned: make(chan struct{}), prefix: b.opts.Agent.LivePrefix + uuid.NewString(), model: model}
	liveImages := liveImageParts(images)
	// Refuse here a prompt publishUser would refuse after admission. If inline
	// image previews exceed the snapshot budget, omit them from the live spool
	// so the prompt still reaches the agent.
	prompt := messageView{id: b.userID(s, t), role: "user", text: text, images: liveImages, created: time.Now().UnixMilli()}
	b.mu.Lock()
	fits := b.fitsLocked(s, t, prompt.cost(s))
	if !fits && len(liveImages) != 0 {
		liveImages = nil
		prompt.images = nil
		fits = b.fitsLocked(s, t, prompt.cost(s))
	}
	b.mu.Unlock()
	if !fits {
		return providersupervisor.WithStatus(http.StatusConflict, fmt.Errorf("this prompt would exceed the snapshot limit while earlier %s turns await native history; retry once history catches up", b.opts.Agent.Name))
	}
	if b.opts.Agent.Replay != nil {
		if err := checkDirectory(s.dir); err != nil {
			return err
		}
	}
	c, err := b.ensureClient(ctx, s)
	if err != nil {
		return err
	}
	if len(images) != 0 && !c.Info().AgentCapabilities.PromptCapabilities.Image {
		return platforms.ErrUnsupported
	}
	// An unknown baseline is not an empty history. Admit such a turn only
	// behind a known one: a retained turn hands over its native end when
	// released, and otherwise the latest native message is the anchor.
	admitted := false
	if b.opts.Agent.Replay != nil {
		if err := b.openReplay(ctx, s, c, t); err != nil {
			return err
		}
		defer func() {
			if !admitted {
				b.closeReplay(s, c)
			}
		}()
	} else {
		t.baseline = b.historyBaseline(ctx, s)
	}
	if ready := b.opts.Agent.Ready; ready != nil {
		ready(ctx, c, s.id, t.model)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !t.baseline.known {
		b.mu.Lock()
		anchored := len(s.retained) != 0 || s.latest.native
		b.mu.Unlock()
		if !anchored {
			return providersupervisor.WithStatus(http.StatusConflict, fmt.Errorf("native %s history is temporarily unreadable; retry shortly", b.opts.Agent.Name))
		}
	}
	claiming := s.unclaimed
	if claiming {
		// Everything that can refuse the prompt comes before the claim.
		if err := b.selectModel(ctx, s, c, t.model); err != nil {
			return err
		}
		if err := b.recheck(s, c); err != nil {
			return b.busyError(err)
		}
		if err := b.record(s); err != nil {
			return err
		}
		// Writing it down takes time too, and the claim can still be undone.
		if err := b.recheck(s, c); err != nil {
			return errors.Join(b.busyError(err), b.unrecord(s))
		}
	}
	t.ctx, t.cancel = context.WithCancel(b.ctx)
	var before db.SessionStatus
	if err := b.sup.BeginTurn(s.id, func() {
		b.mu.Lock()
		if s.unclaimed {
			s.unclaimed = false
			b.sessions[s.id] = s
		}
		before = s.status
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
		if s.unclaimed { // a drain can begin while the session loads
			err = errors.Join(err, b.unrecord(s))
		}
		return providersupervisor.WithStatus(http.StatusConflict, err)
	}
	admitted = true
	if !claiming {
		if err := b.selectModel(ctx, s, c, t.model); err != nil {
			b.abandon(s, t, db.StatusError)
			return err
		}
		if err := b.recheck(s, c); err != nil {
			b.closeReplay(s, c)
			b.abandon(s, t, before)
			return b.busyError(err)
		}
	}
	b.work.Add(1) // the send handler holds a worker reference until return
	go func() {
		defer b.work.Done()
		b.run(c, s, t, text, liveImages, blocks)
	}()
	return nil
}

// selectModel makes c use model for s, unless it is empty or already in use.
func (b *backend) selectModel(ctx context.Context, s *session, c *acpexec.Client, model string) error {
	b.mu.Lock()
	need := model != "" && s.activeModel != model
	if need {
		// Invalidate before mutating so an uncertain/failed acknowledgment
		// never leaves a stale model cached.
		s.activeModel = ""
	}
	b.mu.Unlock()
	if !need {
		return nil
	}
	err := b.configure(ctx, c, s.id, model)
	b.mu.Lock()
	if err == nil {
		s.modelMixed = false
		if s.client == c {
			s.activeModel = model
		}
		b.mu.Unlock()
		return nil
	}
	if partial := (*PartialConfigError)(nil); errors.As(err, &partial) {
		s.modelMixed = true
	}
	// Discard the child whose model state is now uncertain so a later
	// model-less send never reuses an unacknowledged override. An
	// unsaved session would be lost with it, and a refusal is certain.
	rpc := (*acp.RequestError)(nil)
	keep := s.replay.unsaved && errors.As(err, &rpc)
	if s.client == c && !keep {
		s.client = nil
		s.activeModel = ""
	}
	b.mu.Unlock()
	if !keep {
		b.closeReplay(s, c)
		_ = c.Close()
	}
	return err
}

// abandon ends an admitted turn whose prompt is not sent.
func (b *backend) abandon(s *session, t *turn, status db.SessionStatus) {
	t.cancel()
	t.returnMu.Lock()
	close(t.returned)
	t.returnMu.Unlock()
	if b.ctx.Err() != nil {
		return
	}
	b.work.Add(1)
	go func() {
		defer b.work.Done()
		b.publishSettlement(s, t, b.retractedView(s, t), status, func(status db.SessionStatus) {
			b.mu.Lock()
			s.status, s.turn, s.view = status, nil, nil
			s.receipt = providerprotocol.HistoryConfirmation{}
			b.mu.Unlock()
		})
	}()
}

func (b *backend) acpInput(req platforms.SendMessageRequest) (string, []acp.ContentBlock, []platforms.ImageAttachment, error) {
	var blocks []acp.ContentBlock
	var images []platforms.ImageAttachment
	for _, image := range req.Images {
		header, data, ok := strings.Cut(image.URL, ",")
		if !ok || data == "" || !strings.HasPrefix(header, "data:image/") || !strings.HasSuffix(header, ";base64") {
			return "", nil, nil, badRequest(fmt.Sprintf("%s images must be base64 image data URLs", b.opts.Agent.Name))
		}
		mime := strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
		blocks = append(blocks, acp.ImageBlock(data, mime))
		images = append(images, platforms.ImageAttachment{URL: image.URL, Mime: mime})
	}
	text := req.Message
	if strings.TrimSpace(text) != "" {
		blocks = append(blocks, acp.TextBlock(text))
	} else {
		text = ""
	}
	if len(blocks) == 0 {
		return "", nil, nil, badRequest("prompt is required")
	}
	return text, blocks, images, nil
}

func liveImageParts(images []platforms.ImageAttachment) []liveImage {
	if len(images) == 0 {
		return nil
	}
	out := make([]liveImage, 0, len(images))
	for i, img := range images {
		if len(img.URL) <= maxLiveImageBytes {
			out = append(out, liveImage{index: i, img: img})
		}
	}
	return out
}

func (b *backend) run(c *acpexec.Client, s *session, t *turn, text string, liveImages []liveImage, prompt []acp.ContentBlock) {
	defer t.cancel()
	var response acp.PromptResponse
	err := b.publishUser(s, t, text, liveImages...)
	sent := err == nil && t.ctx.Err() == nil
	if sent {
		t.content.Lock()
		t.prompted = true
		t.content.Unlock()
		response, err = c.Prompt(b.ctx, acp.PromptRequest{SessionId: acp.SessionId(s.id), Prompt: prompt})
	}
	if b.opts.Agent.CancelledIsFailure && err == nil && t.ctx.Err() == nil && response.StopReason == acp.StopReasonCancelled {
		err, response.StopReason = &StoppedError{Message: b.lastText(s)}, ""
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
		slog.Warn("Agent prompt failed", "platform", b.opts.Agent.ID, "native_session_id", s.id, "error_type", errorType(err))
	}
	// A prompt never sent cannot reach native history, so nothing is retained.
	var events []providerprotocol.Event
	var view []messageView
	if b.opts.Agent.Replay != nil {
		var failure string
		events, view, failure = b.settleReplay(c, s, t, sent, status == db.StatusError, string(response.StopReason))
		if failure != "" && status == db.StatusDone {
			status = db.StatusError
			events = append(events, errorEvent(s.id, failure))
		}
	} else if sent {
		events, view = b.settledView(s, t, response.StopReason, status != db.StatusDone)
	} else {
		events = b.retractedView(s, t)
	}
	if err != nil && status == db.StatusError && b.opts.Agent.Failure != nil {
		if reason := b.opts.Agent.Failure(err); reason != "" {
			events = append(events, errorEvent(s.id, reason))
		}
	}
	b.publishSettlement(s, t, events, status, func(published db.SessionStatus) {
		b.mu.Lock()
		s.status, s.turn, s.view = published, nil, view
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

// publishSettlement publishes a settled turn's content, status and idle edge,
// then applies idle with that status. A refused event cannot be sent again, so
// the turn then ends as failed without the rest of its content, which native
// history still holds. Only the reason of a failed turn is stored nowhere else.
func (b *backend) publishSettlement(s *session, t *turn, content []providerprotocol.Event, status db.SessionStatus, idle func(db.SessionStatus)) {
	explained := false
	end := func(content []providerprotocol.Event, status db.SessionStatus) error {
		_, err := b.sup.PublishIf(func() bool {
			b.mu.Lock()
			defer b.mu.Unlock()
			return s.turn == t
		}, func(e providerprotocol.Event) {
			switch e.Type {
			case "session.error":
				explained = true
			case "session.idle":
				idle(status)
			}
		}, append(content, statusEvent(s.id, status), event("session.idle", map[string]any{"sessionID": s.id}))...)
		return err
	}
	s.ack.Lock()
	defer s.ack.Unlock()
	if err := end(content, status); err != nil {
		slog.Error("Agent turn content was refused; failing the turn", "platform", b.opts.Agent.ID, "native_session_id", s.id, "error", err)
		reason := slices.DeleteFunc(slices.Clone(content), func(e providerprotocol.Event) bool {
			return explained || e.Type != "session.error"
		})
		if err := end(reason, db.StatusError); err != nil {
			slog.Error("Agent turn end was refused", "platform", b.opts.Agent.ID, "native_session_id", s.id, "error", err)
		}
	}
}

func errorEvent(id, reason string) providerprotocol.Event {
	return event("session.error", map[string]any{"sessionID": id, "error": map[string]string{"message": reason}})
}

func errorType(err error) string {
	var rpc *acp.RequestError
	if errors.As(err, &rpc) {
		return "ACP request rejected"
	}
	if errors.As(err, new(*StoppedError)) {
		return "stopped by the agent"
	}
	return "transport or event recording failure"
}

func (b *backend) abort(ctx context.Context, s *session) error {
	if err := b.lockOp(ctx, s); err != nil {
		return err
	}
	defer b.unlockOp(s)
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
