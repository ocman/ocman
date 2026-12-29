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
	baseline     baseline   // guarded by backend.mu once the turn is published
	imageSkip    int        // un-flushed prior turns sharing baseline before this image turn
	prefix       string
	model        string
	messages     int         // assistant messages started, guarded by backend.mu
	reasoned     string      // last native message that replaced live reasoning, guarded by backend.mu
	recheck      *time.Timer // pending confirmLater, guarded by backend.mu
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
	if req.Delivery != "" || strings.HasPrefix(strings.TrimSpace(req.Message), "!") {
		return platforms.ErrUnsupported
	}
	text, blocks, images, err := acpInput(req)
	if err != nil {
		return err
	}
	if len(text) > maxTextBytes {
		return badRequest("prompt exceeds Antigravity's streaming limit")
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
		return providersupervisor.WithStatus(http.StatusConflict, errors.New("native Antigravity history has not caught up with earlier turns"))
	}
	model := normalizeModel(req.Model)
	if model == "" {
		model = s.defaultModel
	}
	model, err = b.catalog.ResolveModel(ctx, b.opts.CLI, model, req.Reasoning)
	if err != nil {
		return err
	}
	t := &turn{returned: make(chan struct{}), prefix: "agy-live-" + uuid.NewString(), model: model}
	liveImages := liveImageParts(images)
	// Refuse here a prompt publishUser would refuse after admission. If inline
	// image previews exceed the snapshot budget, omit them from the live spool
	// so the prompt still reaches Antigravity.
	prompt := messageView{id: t.prefix + ":user", role: "user", text: text, images: liveImages, created: time.Now().UnixMilli()}
	b.mu.Lock()
	fits := b.fitsLocked(s, t, prompt.cost(s))
	if !fits && len(liveImages) != 0 {
		liveImages = nil
		prompt.images = nil
		fits = b.fitsLocked(s, t, prompt.cost(s))
	}
	b.mu.Unlock()
	if !fits {
		return providersupervisor.WithStatus(http.StatusConflict, errors.New("this prompt would exceed the snapshot limit while earlier Antigravity turns await native history; retry once history catches up"))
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
	var baseSnap *db.HistorySnapshot
	t.baseline, baseSnap = b.historyBaseline(ctx, s)
	if err := ctx.Err(); err != nil {
		return err
	}
	b.reconcilePendingImages(s, baseSnap)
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
		if len(images) != 0 && len(s.retained) != 0 {
			placed := locate(baseSnap, s.retained)
			for i, prior := range s.retained {
				if placed[i] != nil {
					continue
				}
				for _, m := range prior.view {
					if m.native || m.role != "user" {
						continue
					}
					if (text != "" && m.text == text) || (text == "" && m.text != "") {
						t.imageSkip++
					}
				}
			}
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
					b.publishSettlement(s, t, b.retractedView(s, t), db.StatusError, func(status db.SessionStatus) {
						b.mu.Lock()
						s.status, s.turn, s.view = status, nil, nil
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
		b.run(c, s, t, text, images, liveImages, blocks)
	}()
	return nil
}

func acpInput(req platforms.SendMessageRequest) (string, []acp.ContentBlock, []platforms.ImageAttachment, error) {
	var blocks []acp.ContentBlock
	var images []platforms.ImageAttachment
	for _, image := range req.Images {
		header, data, ok := strings.Cut(image.URL, ",")
		if !ok || data == "" || !strings.HasPrefix(header, "data:image/") || !strings.HasSuffix(header, ";base64") {
			return "", nil, nil, badRequest("Antigravity images must be base64 image data URLs")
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

func isRPCError(err error) bool {
	var rpc *acp.RequestError
	return errors.As(err, &rpc)
}

func (b *backend) run(c *acpexec.Client, s *session, t *turn, text string, allImages []platforms.ImageAttachment, liveImages []liveImage, prompt []acp.ContentBlock) {
	defer t.cancel()
	var response acp.PromptResponse
	created := time.Now().UnixMilli()
	err := b.publishUser(s, t, text, liveImages...)
	sent := err == nil && t.ctx.Err() == nil
	recID := t.prefix + ":user"
	staged := false
	if sent {
		if len(allImages) != 0 {
			b.mu.Lock()
			after, skip := t.baseline.after, t.imageSkip
			b.mu.Unlock()
			if recErr := b.appendPromptImageRecord(s, promptImageRecord{
				ID: recID, State: promptImagePending, After: after, Skip: skip, Text: text, Created: created, Images: allImages,
			}); recErr != nil {
				slog.Warn("Staging Antigravity prompt images failed", "native_session_id", s.id, "error", recErr)
			} else {
				staged = true
			}
		}
		response, err = c.Prompt(b.ctx, acp.PromptRequest{SessionId: acp.SessionId(s.id), Prompt: prompt})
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
	if staged {
		b.mu.Lock()
		accepted := err == nil || interrupted || (!isRPCError(err) && len(s.view) > 1)
		b.mu.Unlock()
		state := promptImageRejected
		if accepted {
			state = promptImageConfirmed
		}
		if recErr := b.appendPromptImageRecord(s, promptImageRecord{ID: recID, State: state}); recErr != nil {
			slog.Warn("Finalizing Antigravity prompt images failed", "native_session_id", s.id, "error", recErr)
		}
	}
	// A prompt never sent cannot reach native history, so nothing is retained.
	var events []providerprotocol.Event
	var view []messageView
	if sent {
		events, view = b.settledView(s, t, response.StopReason, status != db.StatusDone)
		if staged && len(view) != 0 && view[0].native && view[0].role == "user" && view[0].id != recID {
			if recErr := b.appendPromptImageRecord(s, promptImageRecord{ID: recID, State: promptImageConfirmed, NativeID: view[0].id}); recErr != nil {
				slog.Warn("Binding Antigravity prompt images to native message failed", "native_session_id", s.id, "error", recErr)
			}
		}
	} else {
		events = b.retractedView(s, t)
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
// history still holds.
func (b *backend) publishSettlement(s *session, t *turn, content []providerprotocol.Event, status db.SessionStatus, idle func(db.SessionStatus)) {
	end := func(content []providerprotocol.Event, status db.SessionStatus) error {
		_, err := b.sup.PublishIf(func() bool {
			b.mu.Lock()
			defer b.mu.Unlock()
			return s.turn == t
		}, func(e providerprotocol.Event) {
			if e.Type == "session.idle" {
				idle(status)
			}
		}, append(content, statusEvent(s.id, status), event("session.idle", map[string]any{"sessionID": s.id}))...)
		return err
	}
	s.ack.Lock()
	defer s.ack.Unlock()
	if err := end(content, status); err != nil {
		slog.Error("Antigravity turn content was refused; failing the turn", "native_session_id", s.id, "error", err)
		if err := end(nil, db.StatusError); err != nil {
			slog.Error("Antigravity turn end was refused", "native_session_id", s.id, "error", err)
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
