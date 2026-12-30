package pluginsmod

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/convevents/v1map"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

type sessionPreviewKey struct{ platform, session string }
type sessionPreviewWatch struct{ cancel context.CancelFunc }

var errPreviewEnded = errors.New("observed turn ended")

func (m *Module) stopSessionPreview(platformID, sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := sessionPreviewKey{platformID, sessionID}
	if watch := m.sessionPreviews[key]; watch != nil {
		watch.cancel()
		delete(m.sessionPreviews, key)
	}
}

// watchSessionPreview gives the stream a short head start before sending the
// prompt. An unavailable stream or slow handshake never fails admission.
func (m *Module) watchSessionPreview(ctx context.Context, pluginID, platformID, sessionID string, previous map[string]struct{}, requested bool) context.CancelFunc {
	noop := func() {}
	if !requested || m.deps.Adapter == nil || !m.sessionCallbackAllowed(ctx, pluginID, plugins.SessionPartialAllowed) {
		return noop
	}
	owner, linked, err := m.plugins.GetPluginSessionPlugin(ctx, platformID, sessionID)
	if err != nil || !linked || owner != pluginID {
		return noop
	}
	// Ownership and cancellation stay on the public session; the events come
	// from the execution running it now, which differs after a switch.
	b, err := m.binding(ctx, platformID, sessionID)
	if err != nil {
		return noop
	}
	adapter, ok := m.deps.Adapter(ctx, b.Platform, b.Session)
	if !ok || !adapter.Capabilities().Events {
		return noop
	}
	m.mu.Lock()
	key := sessionPreviewKey{platformID, sessionID}
	if m.stopping || len(m.sessionPreviews) >= 32 {
		m.mu.Unlock()
		return noop
	}
	if m.sessionPreviews == nil {
		m.sessionPreviews = make(map[sessionPreviewKey]*sessionPreviewWatch)
	}
	if _, watching := m.sessionPreviews[key]; watching {
		m.mu.Unlock()
		return noop
	}
	previewCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	ready := make(chan struct{})
	watch := &sessionPreviewWatch{cancel: cancel}
	m.sessionPreviews[key] = watch
	if !m.workers.Go(func(lifetime context.Context) {
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
		defer cancel()
		defer func() {
			m.mu.Lock()
			if m.sessionPreviews[key] == watch {
				delete(m.sessionPreviews, key)
			}
			m.mu.Unlock()
		}()
		module.RunWithRecover("plugin-session-preview", func() {
			m.streamSessionPreview(previewCtx, adapter, key, b.Session, pluginID, previous, sync.OnceFunc(func() { close(ready) }))
		})
	}) {
		delete(m.sessionPreviews, key)
		cancel()
	}
	m.mu.Unlock()
	grace := time.NewTimer(200 * time.Millisecond)
	defer grace.Stop()
	select {
	case <-ready:
	case <-previewCtx.Done():
	case <-ctx.Done():
	case <-grace.C:
	}
	return cancel
}

func (m *Module) streamSessionPreview(ctx context.Context, adapter platforms.Platform, key sessionPreviewKey, active, pluginID string, previous map[string]struct{}, ready func()) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	// Turn keys follow the active execution, as completion receipts do; the
	// plugin keeps seeing the public session.
	turnPrefix, err := pluginSessionReference(ctx, adapter, active)
	if err != nil {
		return
	}
	wireID := turnPrefix
	if active != key.session {
		if wireID, err = m.pluginWireSession(ctx, key.platform, key.session); err != nil {
			return
		}
	}
	// Bounded, regardless of provider speed or callback latency.
	updates := &previewQueue{}
	var tool func(v1map.ToolCall)
	if m.sessionCallbackAllowed(ctx, pluginID, plugins.SessionActivityAllowed) {
		tool = updates.addTool
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		module.RunWithRecover("plugin-session-preview-source", func() {
			writer := &sessionPreviewWriter{projection: v1map.AssistantPreview{
				SessionID: active, PreviousMessages: previous, MaxBytes: plugins.SessionMaxPartialBytes, Tool: tool,
			}, updates: updates}
			opened := false
			err := adapter.ProxyEvents(ctx, active, &httpx.SSEFrameWriter{Dst: writer}, func() {
				opened = true
				ready()
			})
			outcome := "closed"
			switch {
			case errors.Is(err, errPreviewEnded):
				outcome = "turn_ended"
			case ctx.Err() != nil:
				outcome = "cancelled"
			case err != nil:
				outcome = "source_failed"
			}
			log.WithFields(log.Fields{"outcome": outcome, "opened": opened, "frames": writer.frames, "previews": writer.previews}).Debug("plugin session preview source ended")
		})
	}()
	defer func() { cancel(); <-closed }()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var sequence uint64
	sendText := func(update previewUpdate) {
		turnKey := turnPrefix + ":" + update.message
		if recorded, err := m.plugins.HasPluginSessionCompletion(ctx, pluginID, turnKey); err != nil || recorded {
			return
		}
		sequence++
		turnID := sessionTurnID(turnKey)
		if err := m.SessionBroker().Partial(ctx, pluginID, fmt.Sprintf("preview:%s:%d", turnID, sequence), plugins.SessionPartial{
			SessionID: wireID, TurnID: turnID, Text: update.text,
		}); err != nil && ctx.Err() == nil && sequence == 1 {
			log.Debug("plugin session preview callback failed")
		}
	}
	activityFailed := false
	sendTool := func(call v1map.ToolCall) {
		sequence++
		activity := sessionActivity(wireID, turnPrefix, call)
		if err := m.SessionBroker().Activity(ctx, pluginID, fmt.Sprintf("%s:%d", activity.ActivityID, sequence), activity); err != nil && ctx.Err() == nil && !activityFailed {
			activityFailed = true
			log.Debug("plugin session activity callback failed")
		}
	}
	flush := func() {
		for _, update := range updates.take() {
			switch {
			case ctx.Err() != nil:
				return
			case update.tool != nil:
				sendTool(*update.tool)
			default:
				sendText(update)
			}
		}
	}
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-closed:
			// A short turn can finish before the first tick. Ending the source
			// must not cancel a preview it has already produced.
			flush()
			return
		case <-tick.C:
			flush()
		}
	}
}

// sessionActivity projects a tool call onto the wire. The IDs are hashed like
// turn IDs, which bounds them.
func sessionActivity(sessionID, turnPrefix string, call v1map.ToolCall) plugins.SessionActivity {
	state := plugins.SessionActivityRunning
	switch call.Status {
	case "completed":
		state = plugins.SessionActivityDone
	case "error":
		state = plugins.SessionActivityFailed
	}
	turnKey := turnPrefix + ":" + call.MessageID
	return plugins.SessionActivity{SessionID: sessionID, TurnID: sessionTurnID(turnKey),
		ActivityID: fmt.Sprintf("tool:%x", sha256.Sum256([]byte(turnKey+":"+call.PartID))),
		Tool:       call.Tool, Title: plugins.SessionActivityTitle(call.Description), State: state,
		StartedAt: call.StartedAt, EndedAt: call.EndedAt}
}

// previewUpdate is new text of a message, or a changed tool call.
type previewUpdate struct {
	message, text string
	tool          *v1map.ToolCall
}

// maxPreviewQueue bounds the tool calls waiting for one flush.
const maxPreviewQueue = 100

// previewQueue holds what changed since the last flush: the latest text, and the
// latest state of each tool call, in the order those arrived.
type previewQueue struct {
	mu      sync.Mutex
	updates []previewUpdate
}

func (q *previewQueue) addText(message, text string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.updates = slices.DeleteFunc(q.updates, func(u previewUpdate) bool { return u.tool == nil })
	q.updates = append(q.updates, previewUpdate{message: message, text: text})
}

func (q *previewQueue) addTool(call v1map.ToolCall) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.updates = slices.DeleteFunc(q.updates, func(u previewUpdate) bool { return u.tool != nil && u.tool.PartID == call.PartID })
	if len(q.updates) < maxPreviewQueue {
		q.updates = append(q.updates, previewUpdate{tool: &call})
	}
}

func (q *previewQueue) take() []previewUpdate {
	q.mu.Lock()
	defer q.mu.Unlock()
	updates := q.updates
	q.updates = nil
	return updates
}

type sessionPreviewWriter struct {
	projection v1map.AssistantPreview
	updates    *previewQueue
	frames     int
	previews   int
}

func (w *sessionPreviewWriter) Write(frame []byte) (int, error) {
	w.frames++
	id, text, done := w.projection.Apply(v1map.ParseFrame(frame))
	if done {
		return len(frame), errPreviewEnded
	}
	if id != "" {
		w.previews++
		w.updates.addText(id, text)
	}
	return len(frame), nil
}
