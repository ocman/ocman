package claudeprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// result ends the turn unless accepted input is still outstanding. It honours
// is_error/subtype (an API or execution failure is an error), an interrupt
// (aborted: settled, not failed). Usage limits do not override the outcome.
func (l *live) result(p *proc, raw []byte) {
	l.resultFor(p, raw, nil)
}

func (l *live) resultFor(p *proc, raw []byte, expected *uint64) {
	var r struct {
		IsError        bool     `json:"is_error"`
		Subtype        string   `json:"subtype"`
		TerminalReason string   `json:"terminal_reason"`
		Result         string   `json:"result"`
		Errors         []string `json:"errors"`
	}
	_ = json.Unmarshal(raw, &r)
	l.mu.Lock()
	if expected != nil && l.accepted[p.id] != *expected {
		l.mu.Unlock()
		return
	}
	startErr := l.markStartedLocked(p.id)
	if p.startErr != nil { // latched at the echo: recovery since does not undo it
		startErr = p.startErr
	}
	aborted := p.aborted || strings.HasPrefix(r.TerminalReason, "aborted")
	failed := !aborted && (r.IsError || (r.Subtype != "" && r.Subtype != "success"))
	reason := or(strings.Join(r.Errors, "; "), or(r.Result, or(r.TerminalReason, r.Subtype)))
	if p.refused != nil { // its child is being killed, so even an abort failed
		aborted, startErr = false, p.refused
	}
	if startErr != nil && !aborted {
		if !failed {
			reason = ""
		}
		failed, reason = true, strings.TrimPrefix(reason+"; "+startErr.Error(), "; ")
	}
	// A successful turn whose only output is the result text (a local
	// command such as /cost) renders it, once (spike §4).
	resultOnly := !failed && !aborted && r.Result != "" && !p.replied
	shown := expected != nil && p.deferredShown
	if len(p.pending) == 0 && p.state != "" && p.state != "idle" {
		p.deferredResult, p.deferredShown = slices.Clone(raw), shown
		p.deferredGen = l.accepted[p.id]
		l.armRunCeilingLocked(p)
		l.mu.Unlock()
		return
	}
	p.replied = false
	if len(p.pending) > 0 {
		if aborted {
			p.deferredResult, p.deferredShown = slices.Clone(raw), false // interrupt acknowledgment decides which inputs survived
			p.deferredGen = l.accepted[p.id]
		} else {
			p.ended = slices.Clone(raw)
		}
		l.mu.Unlock()
		var err error
		if failed {
			err = l.errorMessage(p.id, reason)
		} else if resultOnly {
			err = l.resultMessage(p.id, r.Result)
		}
		if err != nil {
			l.publishFailed(p.id, err)
		}
		return
	}
	p.deferredResult, p.ended = nil, nil
	l.stopRunCeilingLocked(p)
	p.busy, p.aborted = false, false
	if p.refused != nil {
		l.stopLocked(p) // the next turn must not join a dying child
	} else {
		l.armProcessIdleLocked(p)
	}
	gen := l.accepted[p.id]
	l.slots.Broadcast()
	l.mu.Unlock()
	testHook("result", p.id)
	if err := l.flushTitle(context.Background(), p.id); err != nil {
		log.WithError(err).WithField("native_session_id", p.id).Warn("writing claude session title")
	}
	if resultOnly && !shown {
		// The turn is over: a refusal is its outcome, not that of a turn
		// accepted meanwhile.
		if err := l.resultMessage(p.id, r.Result); err != nil {
			l.failCurrent(p.id, fmt.Errorf("claude's reply could not be published: %w", err), gen)
			return
		}
	}
	switch {
	case failed && shown:
		l.settle(p.id, db.StatusError, gen)
	case failed:
		l.fail(p.id, errors.New(reason), gen)
	default:
		l.settle(p.id, db.StatusDone, gen)
	}
}

// releaseLocked frees a child whose turn is over without a result to handle.
func (l *live) releaseLocked(p *proc) {
	p.busy, p.ended = false, nil
	l.armProcessIdleLocked(p)
	l.slots.Broadcast()
}

// Background work and schedules keep their hosting process alive, not its
// foreground turn.
func (l *live) armProcessIdleLocked(p *proc) {
	if p.idle != nil {
		p.idle.Stop()
	}
	l.claimYieldLocked()
	if p.busy || len(p.tasks) > 0 || len(p.schedules) > 0 {
		return
	}
	p.idle = time.AfterFunc(l.opts.IdleTimeout, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.procs[p.id] == p && !p.busy && len(p.tasks) == 0 && len(p.schedules) == 0 {
			l.stopLocked(p)
		}
	})
}

// settle ends the open turn: a non-done terminal status, then the idle edge.
// gen is l.accepted when the caller decided the turn was over. Both events
// are published only if, under the publish lock that BeginTurn takes, no
// send was accepted since, none waits to be written, no prompt record is in
// flight and no child is busy: otherwise that work owns the idle edge and a
// stale one would let the queue drain or a routine complete with work
// outstanding.
func (l *live) settle(id string, status db.SessionStatus, gen uint64) {
	// Settle orphaned children, but preserve independently running tasks when
	// only the parent's foreground turn has ended.
	l.mu.Lock()
	children := slices.Clone(l.subs[id])
	l.mu.Unlock()
	events := make([]providerprotocol.Event, 0, len(children)+2)
	for _, child := range children {
		l.mu.Lock()
		childStatus := l.status[child].Status
		p := l.procs[id]
		running := p != nil && (p.tasks[strings.TrimPrefix(child, "agent-")] || p.tasks[l.subagents[child].workflow])
		l.mu.Unlock()
		if running || !l.sup.Active(child) {
			continue
		}
		if childStatus == db.StatusBusy {
			childStatus = status
			if childStatus == db.StatusDone {
				childStatus = db.StatusInterrupted // the parent ended without a child completion
			}
		}
		props, _ := json.Marshal(map[string]any{"sessionID": child, "status": map[string]any{"type": childStatus}})
		events = append(events, providerprotocol.Event{Type: "session.status", Properties: props})
		props, _ = json.Marshal(map[string]any{"sessionID": child})
		events = append(events, providerprotocol.Event{Type: "session.idle", Properties: props})
	}
	if status != db.StatusDone {
		props, _ := json.Marshal(map[string]any{"sessionID": id, "status": map[string]any{"type": status}})
		events = append(events, providerprotocol.Event{Type: "session.status", Properties: props})
	}
	props, _ := json.Marshal(map[string]any{"sessionID": id})
	events = append(events, providerprotocol.Event{Type: "session.idle", Properties: props})
	testHook("settle", id)
	_, err := l.sup.PublishIf(func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		p := l.procs[id]
		current, idle := l.accepted[id] == gen, p == nil || !p.busy
		// A prompt answer in flight (the write to claude, or the record that
		// follows it) must be published before the idle edge: an acknowledged
		// edge ahead of the record keeps the ask as a late resolution forever
		// (pruneCut), so the spool never truncates.
		resolving, waiting := l.resolvingLocked(id), len(l.waits[id]) > 0
		switch {
		case !current || !idle:
		case resolving || waiting:
			// The result beat its sender's ticket cleanup, a write still in
			// flight, or a decision reaching claude ahead of its record:
			// that cleanup (or record) publishes this outcome (turn).
			l.deferred[id] = status
		default:
			delete(l.deferred, id)
		}
		return current && idle && !resolving && !waiting
	}, func(e providerprotocol.Event) {
		var p struct {
			SessionID string `json:"sessionID"`
		}
		_ = json.Unmarshal(e.Properties, &p)
		l.apply(p.SessionID, "", e)
	}, events...)
	if err != nil { // these events are small and valid: only an exhausted sequence refuses them
		log.WithError(err).WithField("native_session_id", id).Error("claude: a turn's end was refused")
		l.mu.Lock()
		if l.accepted[id] == gen {
			l.status[id] = db.Session{Status: db.StatusError}
		}
		l.mu.Unlock()
	}
}

func (l *live) errorMessage(id, text string) error {
	key, event := errorEvent(id, text)
	return l.sup.Publish(event, func() { l.apply(id, key, event) })
}

func errorEvent(id, text string) (key string, event providerprotocol.Event) {
	ts := now()
	info := map[string]any{"id": "msg_err_" + uuid.NewString(), "sessionID": id, "role": "assistant",
		"time":  map[string]any{"created": ts, "completed": ts},
		"error": map[string]any{"name": "UnknownError", "data": map[string]any{"message": text}}}
	props, _ := json.Marshal(map[string]any{"info": info})
	return "m:" + info["id"].(string), providerprotocol.Event{Type: "message.updated", Properties: props}
}

// resultMessage shows a successful turn's result text when the CLI sent no
// assistant message for it. ponytail: like errorMessage it lives in the
// turn's view only; the transcript is authoritative once re-read.
func (l *live) resultMessage(id, text string) error {
	ts, msg := now(), "msg_res_"+uuid.NewString()
	info := map[string]any{"id": msg, "sessionID": id, "role": "assistant", "time": map[string]any{"created": ts, "completed": ts}}
	if err := l.tryEmit(id, "m:"+msg, "message.updated", map[string]any{"info": info}); err != nil {
		return err
	}
	return l.tryPublishPart(id, map[string]any{"id": "prt_res_" + uuid.NewString(), "messageID": msg, "sessionID": id,
		"type": "text", "text": text, "time": map[string]any{"start": ts, "end": ts}})
}

// fail ends a turn with a visible error message and the error status.
func (l *live) fail(id string, err error, gen uint64) {
	if err := l.errorMessage(id, err.Error()); err != nil { // the turn still ends as failed
		log.WithError(err).WithField("native_session_id", id).Error("claude: a turn's failure message was refused")
	}
	l.settle(id, db.StatusError, gen)
}

// failCurrent is fail for a turn that already released its child: once a newer
// turn was accepted, neither the message nor the status may reach it.
func (l *live) failCurrent(id string, err error, gen uint64) {
	key, event := errorEvent(id, err.Error())
	if _, err := l.sup.PublishIf(func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.accepted[id] == gen
	}, func(e providerprotocol.Event) { l.apply(id, key, e) }, event); err != nil {
		log.WithError(err).WithField("native_session_id", id).Error("claude: a turn's failure message was refused")
	}
	l.settle(id, db.StatusError, gen)
}

// testHook lets tests act inside the windows settle closes (a send landing
// between deciding a turn is over and publishing its idle edge, or a prompt
// decision reaching claude before its record is published).
// Atomic: a sender may outlive the test that installed it.
var testHooks atomic.Pointer[func(point, id string)]

func testHook(point, id string) {
	if h := testHooks.Load(); h != nil {
		(*h)(point, id)
	}
}

// abort interrupts the running turn through the control protocol (spike §5)
// and cancels turns still waiting for a slot.
func (l *live) abort(ctx context.Context, id string) error {
	l.mu.Lock()
	for w := range l.waits[id] {
		w.cancelled = true
	}
	l.slots.Broadcast()
	p := l.procs[id]
	if p == nil || !p.busy {
		l.mu.Unlock()
		return nil
	}
	p.aborted = true
	l.mu.Unlock()
	// The interrupt covers only inputs written ahead of it. A turn not yet
	// written was cancelled above and removes its own input; one admitted
	// after the boundary runs after the interrupt and settles itself.
	covered := map[string]bool{}
	data, err := l.controlAt(ctx, p, "", map[string]any{"subtype": "interrupt"}, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		unwritten := map[string]bool{}
		for w := range l.waits[id] {
			if !w.written {
				unwritten[w.input] = true
			}
		}
		for input := range p.pending {
			if !unwritten[input] {
				covered[input] = true
			}
		}
	})
	var response struct {
		Queued []json.RawMessage `json:"still_queued"`
	}
	if err == nil && len(data) > 0 {
		err = json.Unmarshal(data, &response)
	}
	l.mu.Lock()
	if err != nil {
		p.aborted = false
	} else {
		still := map[string]bool{}
		for _, raw := range response.Queued {
			var input string
			if json.Unmarshal(raw, &input) != nil {
				var queued struct {
					UUID string `json:"uuid"`
				}
				_ = json.Unmarshal(raw, &queued)
				input = queued.UUID
			}
			still[input] = true
		}
		for input := range covered {
			if !still[input] {
				delete(p.pending, input)
			}
		}
	}
	l.mu.Unlock()
	l.finishDeferredResult(p)
	return err
}
