package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func (a *Adapter) SetSessionEventSink(sink platforms.SessionEventSink) {
	a.mu.Lock()
	a.sink = sink
	a.mu.Unlock()
}

// SetEventHandler installs the headless permission/question pipeline entry point.
// Events are delivered once per provider sequence, after updating the caches.
// The handler may call adapter operations but must not consume another stream.
func (a *Adapter) SetEventHandler(handler func(providerprotocol.Event)) {
	a.mu.Lock()
	a.onEvent = handler
	a.mu.Unlock()
}

// WatchEvents keeps status and pending prompts current without a browser. Run
// once per adapter, under the runtime's context. Reconnects replay the last
// successfully applied provider-wide sequence, soon after a drop and less
// often while the stream keeps failing. Failures and recovery are logged.
func (a *Adapter) WatchEvents(ctx context.Context) error {
	if !a.Capabilities().Events {
		return platforms.ErrUnsupported
	}
	health := &streamHealth{now: time.Now, onWorking: a.headlessWorking, fields: log.Fields{"platform": string(a.ID()), "endpoint": a.socket}}
	for {
		a.retryAcknowledgments(ctx)
		after := a.cursor()
		// A draining supervisor's acknowledgment route is versioned: it is
		// replaced, not pruned.
		path := "/events?consumer=headless&after=" + strconv.FormatUint(after, 10)
		stable, err := health.watch(func(attempt *streamAttempt) error {
			return a.streamFrom(ctx, "", after, io.Discard, nil, path, !a.draining, attempt)
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		timer := time.NewTimer(health.ended(err, a.cursor(), stable))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (a *Adapter) cursor() uint64 {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.seq
}

// headlessWorking ends the outage once a stream has applied an event or stayed
// open with nothing left to apply.
func (a *Adapter) headlessWorking() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.headlessConnected {
		a.headlessLost = time.Time{}
	}
}

func (a *Adapter) ProxyEvents(ctx context.Context, id string, w io.Writer, flush func()) error {
	if !a.Capabilities().Events || a.draining {
		return platforms.ErrUnsupported
	}
	if a.hello.Capabilities.Replay && id != "" {
		return a.proxySnapshot(ctx, id, w, flush)
	}
	return a.stream(ctx, id, 0, w, flush)
}

func (a *Adapter) stream(ctx context.Context, id string, after uint64, w io.Writer, flush func()) error {
	return a.streamURL(ctx, id, after, w, flush, "/events?"+providerprotocol.LiveNoticesQuery+"=1&after="+strconv.FormatUint(after, 10), false)
}

func (a *Adapter) streamURL(ctx context.Context, id string, after uint64, w io.Writer, flush func(), path string, acknowledge bool, initialLimited ...map[string]bool) error {
	return a.streamFrom(ctx, id, after, w, flush, path, acknowledge, nil, initialLimited...)
}

// streamFrom is streamURL reporting its progress to attempt, if any.
func (a *Adapter) streamFrom(ctx context.Context, id string, after uint64, w io.Writer, flush func(), path string, acknowledge bool, attempt *streamAttempt, initialLimited ...map[string]bool) error {
	a.mu.RLock()
	observedAtStart := a.seq
	a.mu.RUnlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	watchdog := platforms.NewIdleWatchdog(platforms.SSEIdleTimeout, cancel)
	defer watchdog.Stop()
	resp, err := a.request(ctx, "GET", path, nil)
	if err != nil {
		if watchdog.Expired() {
			return platforms.ErrSSEIdleTimeout
		}
		return err
	}
	defer resp.Body.Close()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return fmt.Errorf("provider /events is not SSE")
	}
	if acknowledge {
		a.mu.Lock()
		a.headlessConnected = true
		a.mu.Unlock()
		defer func() {
			a.mu.Lock()
			// Reopening a stream that delivers nothing is the same outage.
			if a.headlessConnected = false; a.headlessLost.IsZero() || a.seq > observedAtStart {
				a.headlessLost = time.Now()
			}
			a.mu.Unlock()
		}()
	}
	attempt.connected()
	scanner := bufio.NewScanner(watchdog.Reader(resp.Body))
	scanner.Buffer(make([]byte, 4096), providerprotocol.MaxEventBytes)
	var data strings.Builder
	var seq uint64
	limited := make(map[string]bool)
	if acknowledge {
		a.mu.RLock()
		for sessionID, live := range a.live {
			limited[sessionID] = live.Status == string(db.StatusLimited)
		}
		a.mu.RUnlock()
	}
	if len(initialLimited) != 0 {
		for sessionID, value := range initialLimited[0] {
			limited[sessionID] = value
		}
	}
	isolated := a.hello.Capabilities.Replay && !acknowledge
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == ": connected" {
			if !acknowledge && w != io.Discard {
				if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
					return err
				}
			}
			continue
		}
		if line == "" {
			if data.Len() > 0 {
				var event providerprotocol.Event
				if err := json.Unmarshal([]byte(data.String()), &event); err != nil {
					return fmt.Errorf("provider event: %w", err)
				}
				if event.Type == providerprotocol.EventSessionNotice && seq == 0 {
					if err := a.forwardNotice(w, flush, id, event, acknowledge); err != nil {
						return err
					}
					data.Reset()
					continue
				}
				if seq <= after {
					return fmt.Errorf("provider event sequence %d is not after %d", seq, after)
				}
				attempt.apply()
				if event, err = a.exactEvent(event); err != nil {
					return fmt.Errorf("provider event: %w", err)
				}
				if a.draining && !isPrompt(event.Type) { // only prompt shapes are version-independent
					attempt.applied()
					after = seq
					data.Reset()
					seq = 0
					continue
				}
				var sessionID string
				if isolated {
					var props platforms.LivePrompt
					err = json.Unmarshal(event.Properties, &props)
					sessionID = eventSession(props)
				} else {
					sessionID, err = a.observe(seq, event)
				}
				if err != nil {
					return err
				}
				attempt.applied()
				if event.Type == providerprotocol.EventReportedUsage || event.Type == providerprotocol.EventSessionPlan || event.Type == providerprotocol.EventSessionCompaction {
					after, seq = seq, 0
					data.Reset()
					continue // internal observation; the browser reads the stored panel
				}
				if event.Type == "session.status" {
					var props struct {
						Status struct {
							Type string `json:"type"`
						} `json:"status"`
					}
					if err := json.Unmarshal(event.Properties, &props); err != nil {
						return err
					}
					limited[sessionID] = props.Status.Type == "limited"
				}
				// A prompt ocman's rules answer is never shown to a browser.
				_, ruled := a.ruleDecision(event)
				if ruled == "" && (id == "" || sessionID == id) {
					// Determine idle validity from this stream's predecessor, never
					// another consumer's newer live state. Old prompts are delivered
					// from the current pending cache, not replayed into the judge.
					oldPrompt := !isolated && seq <= observedAtStart && (strings.HasPrefix(event.Type, "permission.") || strings.HasPrefix(event.Type, "question."))
					if oldPrompt || (event.Type == "session.idle" && limited[sessionID]) {
						after = seq
						data.Reset()
						seq = 0
						continue
					}
					if w != io.Discard {
						payload, err := json.Marshal(event)
						if err != nil {
							return err
						}
						if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", seq, payload); err != nil {
							return err
						}
						if flush != nil {
							flush()
						}
					}
				}
				after = seq
				if acknowledge && a.hello.Capabilities.Replay && event.Type == "session.idle" && !limited[sessionID] {
					if err := a.acknowledge(ctx, sessionID, seq); err != nil {
						return err
					}
				}
			}
			data.Reset()
			seq = 0
			continue
		}
		if strings.HasPrefix(line, "id:") {
			seq, err = strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(line, "id:")), 10, 64)
			if err != nil || seq == 0 {
				return fmt.Errorf("provider event has invalid sequence: %q", line)
			}
		}
		if strings.HasPrefix(line, "data:") {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			if data.Len() > providerprotocol.MaxEventBytes {
				return fmt.Errorf("provider event exceeds size limit")
			}
		}
	}
	if watchdog.Expired() {
		return platforms.ErrSSEIdleTimeout
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return scanner.Err()
}

func isPrompt(typ string) bool {
	return strings.HasPrefix(typ, "permission.") || strings.HasPrefix(typ, "question.")
}

func eventSession(p platforms.LivePrompt) string {
	if id, _ := p["sessionID"].(string); id != "" {
		return id
	}
	for _, key := range []string{"info", "part"} {
		if nested, ok := p[key].(map[string]any); ok {
			if id, _ := nested["sessionID"].(string); id != "" {
				return id
			}
		}
	}
	return ""
}

func (a *Adapter) observe(seq uint64, event providerprotocol.Event) (string, error) {
	a.observeMu.Lock()
	defer a.observeMu.Unlock()
	var p platforms.LivePrompt
	if err := json.Unmarshal(event.Properties, &p); err != nil {
		return "", fmt.Errorf("provider event properties: %w", err)
	}
	id := eventSession(p)
	if event.Type == "permission.replied" {
		// The effective reply decides a tentative Allow-always before the
		// cursor moves past its evidence: a failure ends the stream here.
		pid, _ := p["requestID"].(string)
		if err := a.settleAlways(pid, p["reply"] == "always"); err != nil {
			return "", err
		}
	}
	a.mu.Lock()
	if seq <= a.seq {
		a.mu.Unlock()
		return id, nil
	}
	if event.Type == "session.error" {
		record := a.sink.OnTurnFailure
		a.mu.Unlock()
		return id, a.observeTurnFailure(seq, event, record)
	}
	if event.Type == providerprotocol.EventReportedUsage {
		record := a.sink.OnReportedUsage
		a.mu.Unlock()
		return id, a.observeReportedUsage(seq, event, record)
	}
	if event.Type == providerprotocol.EventSessionPlan {
		record := a.sink.OnSessionPlan
		a.mu.Unlock()
		return id, a.observeSessionPlan(seq, event, record)
	}
	if event.Type == providerprotocol.EventSessionCompaction {
		record := a.sink.OnCompaction
		a.mu.Unlock()
		return id, a.observeCompaction(seq, event, record)
	}
	if id != "" {
		a.known[id] = true
	}
	var status db.SessionStatus
	var resetsAt int64
	idle := false
	switch event.Type {
	case "permission.asked", "question.asked":
		pid, _ := p["id"].(string)
		if pid == "" || id == "" {
			a.mu.Unlock()
			return "", fmt.Errorf("provider prompt missing id or sessionID")
		}
		if a.rules != nil && event.Type == "permission.asked" {
			if reply := a.rules.Decide(p); reply != "" {
				a.seq = seq
				a.ruled[pid] = true
				a.mu.Unlock()
				a.answerByRule(p, reply)
				return id, nil
			}
		}
		if event.Type == "permission.asked" {
			a.permissions[pid] = p
		} else {
			a.questions[pid] = p
		}
		a.promptVersion++
	case "permission.replied", "question.replied", "question.rejected":
		key := "requestID"
		pid, _ := p[key].(string)
		if pid == "" {
			a.mu.Unlock()
			return "", fmt.Errorf("provider reply missing %s", key)
		}
		if event.Type == "permission.replied" {
			delete(a.permissions, pid)
			if a.ruled[pid] {
				// ocman's rules answered it: not a user reply, nothing to record.
				delete(a.ruled, pid)
				a.seq = seq
				a.mu.Unlock()
				return id, nil
			}
		} else {
			delete(a.questions, pid)
		}
		a.promptVersion++
	case "session.status":
		value, _ := p["status"].(map[string]any)
		kind, _ := value["type"].(string)
		switch kind {
		case "busy", "retry":
			status = db.StatusBusy
		case "idle", "done":
			status = db.StatusDone
		case "waiting":
			status = db.StatusWaiting
		case "limited":
			status = db.StatusLimited
		case "error":
			status = db.StatusError
		case "interrupted":
			status = db.StatusInterrupted
		default:
			a.mu.Unlock()
			return "", fmt.Errorf("provider sent unknown status %q", kind)
		}
		if v, ok := value["resetsAt"].(float64); ok {
			resetsAt = int64(v)
		}
	case "session.idle":
		// A stale idle edge cannot settle a rate-limited turn, and keeps a
		// failed turn's error status.
		switch a.live[id].Status {
		case string(db.StatusLimited):
		case string(db.StatusError), string(db.StatusInterrupted):
			idle = true
		default:
			status = db.StatusDone
			idle = true
		}
	}
	if status != "" {
		if id == "" {
			a.mu.Unlock()
			return "", fmt.Errorf("provider status missing sessionID")
		}
		live := a.live[id]
		live.Status = string(status)
		live.ResetsAt = 0
		if status == db.StatusLimited {
			live.ResetsAt = resetsAt
		}
		live.LastEventAt = time.Now()
		a.live[id] = live
	}
	a.seq = seq
	sink := a.sink
	handler := a.onEvent
	a.mu.Unlock()
	if event.Acknowledged {
		// A turn end already acknowledged (and acted on) before this replay:
		// state only, never the queue, routines or the prompt pipeline.
		return id, nil
	}
	if status != "" && sink.OnSessionStatus != nil {
		sink.OnSessionStatus(string(a.ID()), id, status, resetsAt)
	}
	if idle && sink.OnSessionIdle != nil {
		sink.OnSessionIdle(string(a.ID()), id)
	}
	if handler != nil && (event.Type != "session.idle" || idle) {
		event.Properties = append(json.RawMessage(nil), event.Properties...)
		handler(event)
	}
	return id, nil
}
