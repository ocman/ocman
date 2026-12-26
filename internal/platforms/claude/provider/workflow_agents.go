package claudeprovider

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/ocman/ocman/internal/db"
)

// workflowAgent is one agent of a Workflow call as the call's tool part lists
// it in metadata.workflowAgents. The adapter adds its Ocman ID when it is bound.
type workflowAgent struct {
	SessionID string `json:"sessionId"`
	Label     string `json:"label"`
	Phase     string `json:"phase,omitempty"`
}

// workflowLaunch is a Workflow call whose agents are listed on its tool part.
// The part belongs to the reader goroutine.
type workflowLaunch struct {
	parent string // the session that made the call
	part   map[string]any
}

// workflowStarted remembers the open tool part that launched a workflow.
func (l *live) workflowStarted(p *proc, task, call string) {
	parent := p.caller(call)
	if parent.cur == nil {
		return
	}
	for _, part := range parent.cur.parts {
		if part["callID"] == call {
			if p.workflows == nil {
				p.workflows = map[string]workflowLaunch{}
			}
			p.workflows[task] = workflowLaunch{parent: parent.SessionID, part: part}
			return
		}
	}
}

// workflowProgress mirrors a workflow's agents as child sessions. Each event
// carries every agent so far; one without an id has not started yet.
func (l *live) workflowProgress(p *proc, task string, raw []byte) {
	var e struct {
		Progress []struct {
			Type    string `json:"type"`
			AgentID string `json:"agentId"`
			Label   string `json:"label"`
			Phase   string `json:"phaseTitle"`
			State   string `json:"state"`
		} `json:"workflow_progress"`
	}
	if json.Unmarshal(raw, &e) != nil || len(e.Progress) == 0 {
		return
	}
	launch, linked := p.workflows[task]
	parent := launch.parent
	if !linked {
		parent = p.id
	}
	var agents []workflowAgent
	added := false
	for _, a := range e.Progress {
		if a.Type != "workflow_agent" || a.AgentID == "" {
			continue
		}
		child := "agent-" + a.AgentID
		agents = append(agents, workflowAgent{SessionID: child, Label: a.Label, Phase: a.Phase})
		l.mu.Lock()
		_, known := l.subagents[child]
		l.mu.Unlock()
		if !known {
			added = true
			if !l.openSubagent(p, child, parent, a.Label, task) {
				return
			}
		}
		if status, ended := workflowAgentEnd(a.State); ended {
			l.finishSubagent(child, status)
		}
	}
	if linked && added {
		l.publishWorkflowAgents(launch, agents)
	}
}

func workflowAgentEnd(state string) (db.SessionStatus, bool) {
	if state == "error" {
		return db.StatusError, true
	}
	return taskEnd(state)
}

// publishWorkflowAgents updates the launch's tool part while its message is
// still in the live view. Later turns read the list from history instead.
func (l *live) publishWorkflowAgents(launch workflowLaunch, agents []workflowAgent) {
	state, _ := launch.part["state"].(map[string]any)
	metadata, _ := state["metadata"].(map[string]any)
	if metadata == nil {
		return
	}
	metadata["workflowAgents"] = agents
	key, shown := "p:"+launch.part["id"].(string), false
	l.mu.Lock()
	for _, v := range l.view[launch.parent] {
		shown = shown || v.key == key
	}
	l.mu.Unlock()
	if shown {
		l.publish(launch.parent, nil, []map[string]any{launch.part})
	}
}

// workflowEnded settles agents the last progress event left running.
func (l *live) workflowEnded(p *proc, task string, status db.SessionStatus) {
	delete(p.workflows, task)
	var open []string
	l.mu.Lock()
	for id, child := range l.subagents {
		if child.root == p.id && child.workflow == task && l.status[id].Status == db.StatusBusy {
			open = append(open, id)
		}
	}
	l.mu.Unlock()
	for _, id := range open {
		l.finishSubagent(id, status)
	}
}

// workflowRunID names the workflow run that owns a transcript stored as
// <project>/<session>/subagents/workflows/<run>/agent-<id>.jsonl.
func workflowRunID(path, projects string) string {
	rel, err := filepath.Rel(projects, path)
	parts := strings.Split(rel, string(filepath.Separator))
	if err != nil || len(parts) != 6 || parts[2] != "subagents" || parts[3] != "workflows" {
		return ""
	}
	return parts[4]
}

// workflowRun is the run id in a tool result. Other tools' results are
// skipped without copying them: they can hold whole files.
type workflowRun string

func (r *workflowRun) UnmarshalJSON(raw []byte) error {
	*r = ""
	if len(raw) == 0 || raw[0] != '{' || !bytes.Contains(raw, []byte(`"runId"`)) {
		return nil
	}
	var result struct {
		RunID any `json:"runId"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return err
	}
	id, _ := result.RunID.(string)
	*r = workflowRun(id)
	return nil
}

// addWorkflowRuns adds each run parent launched to children: run id -> its
// agents as JSON. Run ids never collide with tool_use ids, so replay archives
// and resume cursors cover both kinds of link in the same map.
func (x *Index) addWorkflowRuns(ctx context.Context, parent string, children map[string]string) error {
	rows, err := x.db.QueryContext(ctx, `SELECT run_id, id, label, phase FROM session
		WHERE parent_id = ? AND run_id != '' AND label != '' ORDER BY time_created, id`, parent)
	if err != nil {
		return err
	}
	defer rows.Close()
	runs := map[string][]workflowAgent{}
	for rows.Next() {
		var run string
		var a workflowAgent
		if err := rows.Scan(&run, &a.SessionID, &a.Label, &a.Phase); err != nil {
			return err
		}
		runs[run] = append(runs[run], a)
	}
	for run, agents := range runs {
		raw, err := json.Marshal(agents)
		if err != nil {
			return err
		}
		children[run] = string(raw)
	}
	return rows.Err()
}

// linkWorkflow lists a run's agents on the call that launched it.
func (c *Converter) linkWorkflow(state map[string]any, run workflowRun) {
	var agents []workflowAgent
	if run == "" || json.Unmarshal([]byte(c.Children[string(run)]), &agents) != nil || len(agents) == 0 {
		return
	}
	state["metadata"].(map[string]any)["workflowAgents"] = agents
}
