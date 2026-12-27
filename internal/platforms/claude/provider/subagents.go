package claudeprovider

import (
	"encoding/json"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/providerprotocol"
)

type subagentSession struct {
	session   db.Session
	root      string
	host      *proc  // the process running it; nil once that process exited
	workflow  string // the workflow task that runs it, if any
	confirmed map[string]string
}

// Child lifecycle is separate from the parent's delegated-task ledger. Only
// agent tasks have conversations; shell and monitor task IDs are not sessions.
func (l *live) subagentEvent(p *proc, raw []byte) {
	var e struct {
		Subtype     string `json:"subtype"`
		TaskID      string `json:"task_id"`
		ToolUseID   string `json:"tool_use_id"`
		TaskType    string `json:"task_type"`
		Description string `json:"description"`
		Status      string `json:"status"`
		Patch       struct {
			Status string `json:"status"`
		} `json:"patch"`
	}
	if json.Unmarshal(raw, &e) != nil || e.TaskID == "" {
		return
	}
	child := "agent-" + e.TaskID
	if e.Subtype == "task_started" {
		if e.ToolUseID != "" && (e.TaskType == "local_agent" || e.TaskType == "") && p.children[e.ToolUseID] == nil {
			l.startSubagent(p, child, e.ToolUseID, e.Description)
		}
		if e.ToolUseID != "" && e.TaskType == "local_workflow" {
			l.workflowStarted(p, e.TaskID, e.ToolUseID)
		}
		return
	}
	l.workflowProgress(p, e.TaskID, raw)
	status := e.Status
	if e.Subtype == "task_updated" {
		status = e.Patch.Status
	} else if e.Subtype != "task_notification" {
		return
	}
	terminal, ended := taskEnd(status)
	if !ended {
		return
	}
	l.workflowEnded(p, e.TaskID, terminal)
	l.mu.Lock()
	active := l.status[child].Status == db.StatusBusy
	l.mu.Unlock()
	if !active {
		return
	}
	for _, c := range p.children {
		if c.SessionID == child {
			if info, _ := c.Live(); info != nil {
				l.publish(child, info, nil)
			}
			c.Finish()
			c.Messages, c.Parts = nil, nil
			break
		}
	}
	l.finishSubagent(child, terminal)
}

// taskEnd maps a task's status to the outcome of its session.
func taskEnd(status string) (db.SessionStatus, bool) {
	switch status {
	case "completed", "done":
		return db.StatusDone, true
	case "failed":
		return db.StatusError, true
	case "killed", "stopped":
		return db.StatusInterrupted, true
	}
	return "", false
}

// caller returns the conversation holding an open tool call: a subagent's, or
// the root session's.
func (p *proc) caller(call string) *Converter {
	for _, c := range p.children {
		if c.cur != nil && c.cur.tools[call] != nil {
			return c
		}
	}
	return p.conv
}

func (l *live) startSubagent(p *proc, child, call, title string) {
	parent := p.caller(call)
	if !l.openSubagent(p, child, parent.SessionID, title, "") {
		return
	}
	p.children[call] = &Converter{SessionID: child}
	if part := parent.Link(call, child); part != nil {
		l.publish(parent.SessionID, nil, []map[string]any{part})
	}
}

// openSubagent announces a running child session of parent. workflow is the
// task that runs it, empty for a Task/Agent call.
func (l *live) openSubagent(p *proc, child, parent, title, workflow string) bool {
	s := db.Session{ID: child, ParentID: parent, Directory: p.dir, Title: title, TimeCreated: now(), TimeUpdated: now(), Status: db.StatusBusy}
	props, _ := json.Marshal(map[string]any{"sessionID": child, "info": map[string]any{
		"id": child, "parentID": s.ParentID, "directory": s.Directory, "title": title,
		"time": map[string]any{"created": s.TimeCreated, "updated": s.TimeUpdated},
	}})
	// Metadata must be available to the identity probe before consumers see
	// the first child event. It is never written to root-session ownership.
	if err := l.sup.Publish(providerprotocol.Event{Type: "session.created", Properties: props}, func() {
		l.mu.Lock()
		l.subagents[child] = subagentSession{session: s, root: p.id, host: p, workflow: workflow}
		l.subs[p.id] = append(l.subs[p.id], child)
		l.mu.Unlock()
	}); err != nil {
		l.publishFailed(p.id, err)
		return false
	}
	l.emit(child, "", "session.status", map[string]any{"sessionID": child, "status": map[string]string{"type": "busy"}})
	return true
}

func (l *live) finishSubagent(child string, status db.SessionStatus) {
	l.mu.Lock()
	_, known := l.subagents[child]
	active := l.status[child].Status == db.StatusBusy
	l.mu.Unlock()
	if !known || !active {
		return
	}
	var events []providerprotocol.Event
	if status != db.StatusDone {
		props, _ := json.Marshal(map[string]any{"sessionID": child, "status": map[string]string{"type": string(status)}})
		events = append(events, providerprotocol.Event{Type: "session.status", Properties: props})
	}
	props, _ := json.Marshal(map[string]any{"sessionID": child})
	events = append(events, providerprotocol.Event{Type: "session.idle", Properties: props})
	// Never publish idle after a failed terminal-status write. Parent recovery
	// retries children whose spool still has an open turn.
	if _, err := l.sup.PublishIf(func() bool { return true }, func(e providerprotocol.Event) { l.apply(child, "", e) }, events...); err != nil {
		l.publishFailed(child, err)
	}
}
