package asides

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

const (
	// Event tells browsers to reread a conversation's asides.
	Event = "ocman.asides.changed"

	maxQuestionBytes = 16_000
	maxAnswerBytes   = 100_000
	maxPerRoot       = 8  // unfinished asides in one conversation
	maxRunning       = 8  // helpers on this machine
	maxAdmitted      = 32 // unfinished asides on this machine, waiting ones included
	answerTimeout    = 5 * time.Minute
	cleanupInterval  = 5 * time.Minute
	cleanupTimeout   = 30 * time.Second

	interrupted = "Ocman restarted before this was answered."
	stopped     = "Stopped before it was answered."
)

type Deps struct {
	Store  *state.DB
	Lookup func(platforms.ID) (platforms.Platform, bool)
	// Conversation names the conversation a session route resolved to.
	Conversation func(*http.Request) Conversation
	// Snapshot reads the main conversation, including output history lacks.
	Snapshot  func(context.Context, Conversation) (Snapshot, error)
	Broadcast func(event string, data []byte)
}

type Module struct {
	deps    Deps
	store   store
	workers module.Workers
	slots   chan struct{}
	timeout time.Duration

	mu      sync.Mutex
	running map[string]context.CancelFunc // by helper ID
}

func NewModule(d Deps) *Module {
	return &Module{deps: d, store: store{d.Store}, slots: make(chan struct{}, maxRunning), timeout: answerTimeout, running: map[string]context.CancelFunc{}}
}

func (*Module) Name() string { return "asides" }

func (m *Module) Routes(r module.Router) {
	r.Handle("GET /api/session/{id}/asides", m.handleList)
	r.Handle("POST /api/session/{id}/asides", m.handleAsk)
	r.Handle("POST /api/session/{id}/asides/{number}/{operation}", m.handleOperation)
}

// Start fails what a previous process left unfinished: its helper is gone.
func (m *Module) Start(ctx context.Context) error {
	m.workers.Bind(ctx)
	return m.store.interrupt(context.WithoutCancel(ctx), interrupted, time.Now().UnixMilli())
}

// Run removes helpers earlier runs left behind and joins running ones.
func (m *Module) Run(ctx context.Context) {
	defer m.workers.Close()
	module.Every(ctx, "aside-helper-cleanup", cleanupInterval, m.cleanHelpers)
}

func (m *Module) cleanHelpers(ctx context.Context) {
	helpers, err := m.store.helpers(ctx)
	if err != nil {
		log.WithError(err).Warn("listing leftover side question helpers")
		return
	}
	for _, h := range helpers {
		m.mu.Lock()
		_, active := m.running[h.id]
		m.mu.Unlock()
		if !active {
			m.clean(ctx, h)
		}
	}
}

// clean forgets a helper only once its platform confirmed it is gone.
func (m *Module) clean(ctx context.Context, h helper) {
	p, ok := m.helper(h.platform)
	if !ok {
		return // its connection may come back
	}
	ctx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	err := p.CleanToolFreeHelper(ctx, h.id)
	if err == nil {
		err = m.store.forgetHelper(ctx, h.id)
	}
	if err != nil {
		log.WithError(err).WithFields(log.Fields{"helper_session_id": h.id, "platform": h.platform}).Warn("cleaning side question helper")
	}
}

func (m *Module) helper(platform string) (platforms.ToolFreeHelper, bool) {
	p, ok := m.deps.Lookup(platforms.ID(platform))
	if !ok || !p.Capabilities().Asides {
		return nil, false
	}
	h, ok := p.(platforms.ToolFreeHelper)
	return h, ok
}

// Do runs one operation on this machine's asides; platform is owner-local.
// Expected refusals are in Result, so they survive the remote boundary.
func (m *Module) Do(ctx context.Context, platform string, req Request) (Result, error) {
	if req.Operation == Quote {
		text, shares, err := m.quote(ctx, req.Root, req.Numbers)
		return settle(Result{Quote: text, Shares: shares}, err)
	}
	number, err := m.do(ctx, platform, req)
	if err != nil {
		return settle(Result{}, err)
	}
	asides, err := m.store.list(ctx, req.Root, maxListed, req.Number)
	return Result{Asides: asides, Number: number}, err
}

func settle(result Result, err error) (Result, error) {
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return Result{Refused: refusal}, nil
	}
	return result, err
}

func (m *Module) do(ctx context.Context, platform string, req Request) (int, error) {
	now := time.Now().UnixMilli()
	switch req.Operation {
	case List:
		return 0, nil
	case Ask, Reply, Retry:
		return m.ask(ctx, platform, req, now)
	case Stop:
		k, ok, err := m.store.running(ctx, req.Root, req.Number)
		if err != nil || !ok {
			return req.Number, err // already finished
		}
		// Settle first, so the run's own cancellation error changes nothing.
		if _, err := m.store.finish(ctx, k, "", stopped, now); err != nil {
			return 0, err
		}
		m.cancel(k.helper)
	case Dismiss, Restore:
		if err := m.store.dismiss(ctx, req.Root, req.Number, req.Operation == Dismiss); err != nil {
			return 0, err
		}
	case Shared:
		if err := m.store.share(ctx, req.Root, req.Shares); err != nil {
			return 0, err
		}
	default:
		return 0, refuse(http.StatusBadRequest, "Unknown side question operation.")
	}
	m.changed(platform, req.Root)
	return req.Number, nil
}

func (m *Module) ask(ctx context.Context, platform string, req Request, now int64) (int, error) {
	question := strings.TrimSpace(req.Question)
	switch {
	case req.Operation != Retry && question == "":
		return 0, refuse(http.StatusBadRequest, "Enter a side question.")
	case len(question) > maxQuestionBytes:
		return 0, refuse(http.StatusRequestEntityTooLarge, "That side question is too long.")
	case req.Operation != Ask && req.Number <= 0:
		return 0, errUnknown
	}
	h, ok := m.helper(platform)
	if !ok {
		return 0, errUnsupported
	}
	number := req.Number
	if req.Operation == Ask {
		number = 0
	}
	// Reserve before the row is visible: a Stop then always finds the run, and
	// the sweeper never takes its helper for a leftover.
	id := platforms.NewHelperID()
	runCtx, ok := m.reserve(id)
	if !ok {
		return 0, refuse(http.StatusTooManyRequests, "This machine is answering too many side questions. Try again when one finishes.")
	}
	handed := false
	defer func() {
		if !handed {
			m.release(id)
		}
	}()
	k, question, err := m.store.begin(ctx, req.Root, number, question, id, platform, req.Operation == Retry, maxPerRoot, now)
	if err != nil {
		return 0, err
	}
	// Read after begin: concurrent asides see each other's finished answers.
	asides, err := m.store.list(ctx, req.Root, recentAsides, k.number)
	if err != nil {
		_, _ = m.store.finish(context.WithoutCancel(ctx), k, "", "Earlier side questions could not be read.", now)
		return 0, err
	}
	run := platforms.ToolFreeHelperRequest{ID: k.helper, SessionID: req.Binding, Directory: req.Snapshot.Directory, Model: req.Snapshot.Model,
		System: systemPrompt, Prompt: buildPrompt(req.Snapshot, asides, k.number, question)}
	handed = m.workers.Go(func(lifetime context.Context) {
		defer context.AfterFunc(lifetime, func() { m.cancel(id) })()
		m.answer(lifetime, runCtx, h, platform, k, run)
	})
	if !handed {
		return 0, refuse(http.StatusServiceUnavailable, "Ocman is shutting down.")
	}
	m.changed(platform, req.Root)
	return k.number, nil
}

// reserve admits one run. Its time limit covers waiting for a slot too.
func (m *Module) reserve(helper string) (context.Context, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.running) >= maxAdmitted {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
	m.running[helper] = cancel
	return ctx, true
}

// cancel stops a run; it is a no-op for one that already ended.
func (m *Module) cancel(helper string) {
	m.mu.Lock()
	cancel := m.running[helper]
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *Module) release(helper string) {
	m.cancel(helper)
	m.mu.Lock()
	delete(m.running, helper)
	m.mu.Unlock()
}

func (m *Module) answer(lifetime, ctx context.Context, h platforms.ToolFreeHelper, platform string, k key, run platforms.ToolFreeHelperRequest) {
	defer m.release(k.helper)
	fields := log.Fields{"session_id": run.SessionID, "helper_session_id": k.helper, "aside": k.number, "platform": platform}
	answer, failure := "", "Ocman could not run this side question."
	settled := context.WithoutCancel(ctx)
	defer func() {
		if lifetime.Err() == nil { // otherwise the next start cleans up
			m.clean(settled, helper{id: k.helper, platform: platform})
		}
	}()
	module.RunWithRecover("aside", func() {
		select {
		case m.slots <- struct{}{}:
			defer func() { <-m.slots }()
		case <-ctx.Done():
		}
		if ctx.Err() != nil { // stopped or timed out before it started
			failure = describe(ctx.Err())
			return
		}
		result, err := h.RunToolFreeHelper(ctx, run)
		if errors.Is(err, platforms.ErrHelperNotCleaned) && result != nil && result.Text != "" {
			err = nil // the answer is good; clean tries the helper again
		}
		if err == nil && (result == nil || strings.TrimSpace(result.Text) == "") {
			err = errors.New("the agent returned no answer")
		}
		if err != nil {
			failure = describe(err)
			if lifetime.Err() == nil && !errors.Is(err, context.Canceled) {
				log.WithError(err).WithFields(fields).Warn("answering side question")
			}
			return
		}
		answer, failure = strings.TrimSpace(result.Text), ""
		if len(answer) > maxAnswerBytes {
			answer = strings.ToValidUTF8(answer[:maxAnswerBytes], "") + "\n\n[Answer shortened]"
		}
	})
	if failure != "" && lifetime.Err() != nil {
		return // the next start marks it interrupted
	}
	done, err := m.store.finish(settled, k, answer, failure, time.Now().UnixMilli())
	if err != nil {
		log.WithError(err).WithFields(fields).Error("saving side question answer")
		return
	}
	if done {
		m.changed(platform, k.root)
	}
}

// describe words a helper failure for the card.
func describe(err error) string {
	switch {
	case errors.Is(err, platforms.ErrUnsupported):
		return "This platform version cannot guarantee a session without tools."
	case errors.Is(err, platforms.ErrHelperToolAccess):
		return "The answer was discarded because the agent could have used tools."
	case errors.Is(err, context.DeadlineExceeded):
		return "The agent took too long to answer."
	case errors.Is(err, platforms.ErrPlatformUnreachable):
		return "The agent could not be reached."
	}
	text := strings.Join(strings.Fields(err.Error()), " ")
	if len(text) > 300 {
		text = strings.ToValidUTF8(text[:300], "") + "…"
	}
	return "The agent could not answer: " + text
}

func (m *Module) changed(platform, root string) {
	if m.deps.Broadcast == nil {
		return
	}
	data, _ := json.Marshal(map[string]string{"platform": platform, "sessionID": root})
	m.deps.Broadcast(Event, data)
}

// route sends the operation to the conversation's owner and fails closed when
// that machine is disconnected or too old.
func (m *Module) route(ctx context.Context, c Conversation, req Request) (Result, error) {
	req.Root, req.Binding = c.Root, c.Binding
	if !c.remote() {
		return m.Do(ctx, c.Platform, req)
	}
	p, ok := m.deps.Lookup(platforms.ID(c.Platform))
	if !ok {
		return Result{}, platforms.ErrPlatformUnreachable
	}
	remote, ok := p.(Remote)
	if !ok {
		return Result{}, platforms.ErrUnsupported
	}
	return remote.Asides(ctx, req)
}

func (m *Module) serve(w http.ResponseWriter, r *http.Request, req Request) {
	c := m.deps.Conversation(r)
	if req.Operation.asks() {
		p, ok := m.deps.Lookup(platforms.ID(c.Platform))
		if !ok {
			writeError(w, platforms.ErrPlatformUnreachable)
			return
		}
		if !p.Capabilities().Asides {
			writeError(w, errUnsupported)
			return
		}
		snapshot, err := m.deps.Snapshot(r.Context(), c)
		if err != nil {
			writeError(w, err)
			return
		}
		req.Snapshot = snapshot
	}
	result, err := m.route(r.Context(), c, req)
	if err == nil && result.Refused != nil {
		err = result.Refused
	}
	if err != nil {
		if req.Operation == List && errors.Is(err, platforms.ErrUnsupported) {
			httpx.WriteJSON(w, Result{Asides: []Aside{}}) // an older owner has none
			return
		}
		writeError(w, err)
		return
	}
	if result.Asides == nil {
		result.Asides = []Aside{}
	}
	httpx.WriteJSON(w, result)
}

func writeError(w http.ResponseWriter, err error) {
	var refusal *Refusal
	switch {
	case errors.As(err, &refusal):
		http.Error(w, refusal.Message, refusal.Status)
	case errors.Is(err, platforms.ErrUnsupported):
		http.Error(w, "Update Ocman on the session's machine to use side questions.", http.StatusNotImplemented)
	case errors.Is(err, platforms.ErrRemoteOffline), errors.Is(err, platforms.ErrPlatformUnreachable):
		http.Error(w, "The session's machine or agent is not connected.", http.StatusServiceUnavailable)
	default:
		httpx.WritePlatformError(w, "side question", err)
	}
}

func (m *Module) handleList(w http.ResponseWriter, r *http.Request) {
	m.serve(w, r, Request{Operation: List})
}

func (m *Module) handleAsk(w http.ResponseWriter, r *http.Request) {
	var body struct{ Question string }
	if httpx.ReadJSON(w, r, 2*maxQuestionBytes, &body) {
		m.serve(w, r, Request{Operation: Ask, Question: body.Question})
	}
}

func (m *Module) handleOperation(w http.ResponseWriter, r *http.Request) {
	number, err := strconv.Atoi(r.PathValue("number"))
	if err != nil || number <= 0 {
		writeError(w, errUnknown)
		return
	}
	if r.PathValue("operation") == "continue" {
		m.handleContinue(w, r, number)
		return
	}
	req := Request{Operation: Operation(r.PathValue("operation")), Number: number}
	switch req.Operation {
	case Reply:
		var body struct{ Question string }
		if !httpx.ReadJSON(w, r, 2*maxQuestionBytes, &body) {
			return
		}
		req.Question = body.Question
	case Retry, Stop, Dismiss, Restore:
	default:
		http.NotFound(w, r)
		return
	}
	m.serve(w, r, req)
}
