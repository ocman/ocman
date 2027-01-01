package claudeprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// Claude Code's session-scoped schedules (CronCreate, ScheduleWakeup and
// /loop) live in the CLI process and fire only while it runs. Claude reports
// them to a Stop hook as session_crons, so every managed child registers an
// SDK Stop callback and keeps the snapshot of its latest turn end. The CLI has
// no control request that cancels one schedule, so a switch stops them by
// ending the session's child; --resume may restore them if Claude Code
// resumes the session later.
const scheduleCallback = "ocman-session-schedules"

// processWorkID prefixes the ID of a child whose schedules are unknown: one
// that has not ended a turn yet, changed its schedules since, or runs a CLI
// that does not report them. The child's sequence number follows, so a
// retried stop never names the session's replacement child.
const processWorkID = "claude-process"

func processWork(p *proc) string { return fmt.Sprintf("%s:%d", processWorkID, p.seq) }

// sessionCron is one session_crons entry of Claude's Stop hook input.
type sessionCron struct {
	ID        string `json:"id"`
	Schedule  string `json:"schedule"`
	Recurring bool   `json:"recurring"`
	Prompt    string `json:"prompt"`
}

// scheduleTools change a session's schedules while a turn runs.
var scheduleTools = []string{"CronCreate", "CronDelete", "ScheduleWakeup"}

func scheduleHooks() map[string]any {
	return map[string]any{"Stop": []any{map[string]any{"matcher": nil, "hookCallbackIds": []string{scheduleCallback}}}}
}

// observeSchedules answers the Stop callback at once and records its
// session_crons. A missing list leaves the schedules unknown.
func (l *live) observeSchedules(p *proc, requestID string, input json.RawMessage) {
	var hook struct {
		Crons *[]sessionCron `json:"session_crons"`
	}
	_ = json.Unmarshal(input, &hook)
	l.mu.Lock()
	p.schedules, p.schedulesKnown = nil, hook.Crons != nil
	if hook.Crons != nil {
		p.schedules = slices.Clone(*hook.Crons)
	}
	l.mu.Unlock()
	_ = l.write(p, map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": requestID, "response": map[string]any{}}})
}

// observeScheduleTools invalidates the last snapshot when Claude calls a tool
// that creates or deletes a schedule; the next Stop reports the result.
func (l *live) observeScheduleTools(p *proc, raw []byte) {
	if !slices.ContainsFunc(scheduleTools, func(name string) bool { return bytes.Contains(raw, []byte(name)) }) {
		return
	}
	var m struct {
		Message struct {
			Content []struct {
				Type string `json:"type"`
				Name string `json:"name"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	for _, block := range m.Message.Content {
		if block.Type == "tool_use" && slices.Contains(scheduleTools, block.Name) {
			l.mu.Lock()
			p.schedulesKnown, p.schedules = false, nil
			l.mu.Unlock()
			return
		}
	}
}

func (l *live) serveNativeWork(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/sessions/") || !strings.HasSuffix(r.URL.Path, "/native-work") {
		return false
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/sessions/"), "/native-work")
	switch r.Method {
	case http.MethodGet:
		providersupervisor.WriteJSON(w, http.StatusOK, l.nativeWork(id))
	case http.MethodPost:
		var req providerprotocol.StopNativeWorkRequest
		err := providersupervisor.Decode(r, &req)
		if err == nil {
			err = l.stopNativeWork(r.Context(), id, req.IDs)
		}
		reply(w, nil, err)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
	return true
}

// nativeWork lists the schedules of the session's running child. Without a
// child nothing fires. A child whose schedules are unknown is listed as one
// item: stopping it is the only way to stop whatever it holds. A stopped
// child that has not exited yet keeps listing the IDs its stop named.
func (l *live) nativeWork(id string) []platforms.NativeWork {
	l.mu.Lock()
	defer l.mu.Unlock()
	work := []platforms.NativeWork{}
	if p := l.procs[id]; p != nil {
		work = append(work, procWork(p)...)
	}
	for _, p := range l.retiringLocked(id) {
		for _, item := range retiringWork(p) {
			if !slices.ContainsFunc(work, func(w platforms.NativeWork) bool { return w.ID == item.ID }) {
				work = append(work, item)
			}
		}
	}
	return work
}

// holdsWork reports a child with schedules, or possibly unreported ones, or
// with background tasks that can still owe a turn.
func (l *live) holdsWork() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	holds := func(p *proc) bool { return len(procWork(p)) > 0 || len(p.tasks) > 0 }
	for _, p := range l.procs {
		if holds(p) {
			return true
		}
	}
	for p := range l.retiring {
		if holds(p) {
			return true
		}
	}
	return false
}

func procWork(p *proc) []platforms.NativeWork {
	if !p.schedulesKnown {
		return []platforms.NativeWork{{ID: processWork(p), Kind: "loop",
			Description: "The running Claude Code process for this session may hold session-scoped schedules (CronCreate, ScheduleWakeup or /loop) that it has not reported yet; stopping ends that process."}}
	}
	var work []platforms.NativeWork
	for _, cron := range p.schedules {
		item := platforms.NativeWork{ID: "cron:" + cron.ID, Kind: "timer", Description: scheduleDescription(cron.Prompt), When: "cron " + cron.Schedule + ", once"}
		if cron.Recurring {
			item.Kind, item.When = "schedule", "cron "+cron.Schedule+", recurring"
		}
		work = append(work, item)
	}
	return work
}

// retiringWork lists the IDs a stop named for p, or, for a child stopped for
// another reason, its last known work.
func retiringWork(p *proc) []platforms.NativeWork {
	if len(p.stopIDs) == 0 {
		return procWork(p)
	}
	work := make([]platforms.NativeWork, 0, len(p.stopIDs))
	for _, id := range p.stopIDs {
		work = append(work, platforms.NativeWork{ID: id, Kind: "loop",
			Description: "A stopped Claude Code process for this session has not exited yet and may still run this work; stopping waits for it to end."})
	}
	return work
}

func intersects(work []platforms.NativeWork, ids []string) bool {
	return slices.ContainsFunc(work, func(w platforms.NativeWork) bool { return slices.Contains(ids, w.ID) })
}

func scheduleDescription(prompt string) string {
	switch prompt {
	case "<<autonomous-loop-dynamic>>":
		return "Self-paced Claude Code /loop: the next iteration continues unfinished work, tends the branch's pull request and runs cleanup passes, at an interval Claude chooses."
	case "<<autonomous-loop>>":
		return "Claude Code /loop running its built-in maintenance prompt (or the project's loop.md): continue unfinished work, tend the branch's pull request and run cleanup passes."
	}
	return "Claude Code scheduled prompt: " + prompt
}

// stopNativeWork ends the session's child when it runs any of the named
// work, and returns once every stopped child of the session holding named
// work has exited. Work that already ended, including a child that is gone,
// is not an error. A retry after a cancelled wait waits for the same child
// and leaves a replacement child running.
func (l *live) stopNativeWork(ctx context.Context, id string, ids []string) error {
	l.mu.Lock()
	var exiting []*proc
	for _, p := range l.retiringLocked(id) {
		if intersects(retiringWork(p), ids) {
			exiting = append(exiting, p)
		}
	}
	if p := l.procs[id]; len(exiting) == 0 && p != nil && intersects(procWork(p), ids) {
		p.stopIDs = slices.Clone(ids)
		l.stopLocked(p)
		select {
		case <-p.done:
		default:
			exiting = append(exiting, p)
		}
	}
	l.mu.Unlock()
	for _, p := range exiting {
		select {
		case <-p.done:
		case <-ctx.Done():
			return fmt.Errorf("claude session %s still running its schedules: %w", id, ctx.Err())
		}
	}
	return nil
}
