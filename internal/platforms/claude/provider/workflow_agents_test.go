package claudeprovider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
)

const (
	workflowCall  = `{"type":"assistant","message":{"id":"launch","role":"assistant","content":[{"type":"tool_use","id":"wf-call","name":"Workflow","input":{"script":"x"}}]}}`
	workflowStart = `{"subtype":"task_started","task_type":"local_workflow","task_id":"flow","tool_use_id":"wf-call","description":"Audit","workflow_name":"audit"}`
)

func workflowProgress(subtype, extra string, agents ...string) []byte {
	return []byte(`{"subtype":"` + subtype + `","task_id":"flow","tool_use_id":"wf-call"` + extra + `,"workflow_progress":[{"type":"workflow_phase","index":1,"title":"Find"},` + strings.Join(agents, ",") + `]}`)
}

func workflowAgentRow(id, label, state string) string {
	return `{"type":"workflow_agent","index":1,"label":"` + label + `","phaseIndex":1,"phaseTitle":"Find","agentId":"` + id + `","state":"` + state + `"}`
}

func runningWorkflow(t *testing.T) (*live, *proc) {
	t.Helper()
	l, p := sdkLifecycle(t)
	if err := l.handle(p, []byte(workflowCall)); err != nil {
		t.Fatal(err)
	}
	l.system(p, []byte(workflowStart))
	l.system(p, workflowProgress("task_progress", "", workflowAgentRow("a", "find:a", "start"), workflowAgentRow("b", "find:b", "progress"),
		`{"type":"workflow_agent","index":3,"label":"queued","phaseTitle":"Find","state":"start"}`))
	return l, p
}

func TestWorkflowAgentsAreLiveChildren(t *testing.T) {
	l, p := runningWorkflow(t)
	for id, title := range map[string]string{"agent-a": "find:a", "agent-b": "find:b"} {
		child := l.subagents[id].session
		if l.status[id].Status != db.StatusBusy || child.Title != title || child.ParentID != p.id {
			t.Fatalf("%s: status %q, session %+v", id, l.status[id].Status, child)
		}
	}
	if len(l.subagents) != 2 {
		t.Fatalf("an agent without an identity became a session: %+v", l.subagents)
	}

	// The launch turn ends long before the workflow does.
	l.result(p, []byte(`{"subtype":"success"}`))
	if p.busy || l.status["agent-a"].Status != db.StatusBusy {
		t.Fatalf("parent busy=%v, running agent=%q", p.busy, l.status["agent-a"].Status)
	}

	l.system(p, workflowProgress("task_progress", "", workflowAgentRow("a", "find:a", "done"), workflowAgentRow("b", "find:b", "error")))
	if a, b := l.status["agent-a"].Status, l.status["agent-b"].Status; a != db.StatusDone || b != db.StatusError {
		t.Fatalf("finished agents: a=%q b=%q", a, b)
	}
}

func TestWorkflowEndSettlesRemainingAgents(t *testing.T) {
	for status, want := range map[string]db.SessionStatus{"completed": db.StatusDone, "failed": db.StatusError, "killed": db.StatusInterrupted, "stopped": db.StatusInterrupted} {
		t.Run(status, func(t *testing.T) {
			l, p := runningWorkflow(t)
			l.system(p, workflowProgress("task_progress", "", workflowAgentRow("a", "find:a", "done"), workflowAgentRow("b", "find:b", "progress")))
			l.system(p, []byte(`{"subtype":"task_updated","task_id":"flow","patch":{"status":"`+status+`"}}`))
			if a, b := l.status["agent-a"].Status, l.status["agent-b"].Status; a != db.StatusDone || b != want {
				t.Fatalf("a=%q, b=%q, want done and %q", a, b, want)
			}
		})
	}
}

func TestWorkflowAgentsSettleWhenProcessEndsInLaterTurn(t *testing.T) {
	l, p := runningWorkflow(t)
	l.emit(p.id, "", "session.status", map[string]any{"sessionID": p.id, "status": map[string]string{"type": "busy"}})
	p.busy = false
	clear(p.tasks)
	l.settle(p.id, db.StatusError, l.accepted[p.id])
	if got := l.status["agent-a"].Status; got != db.StatusError {
		t.Fatalf("agent outlived its process as %q", got)
	}
}

// partAgents returns the agents a workflow tool part names, as id/label/phase.
func partAgents(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var part struct {
		Tool  string `json:"tool"`
		State struct {
			Metadata struct {
				Agents []struct{ SessionID, Label, Phase string } `json:"workflowAgents"`
			} `json:"metadata"`
		} `json:"state"`
	}
	if err := json.Unmarshal(raw, &part); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range part.State.Metadata.Agents {
		out = append(out, a.SessionID+"/"+a.Label+"/"+a.Phase)
	}
	return out
}

func TestWorkflowPartNamesLiveAgents(t *testing.T) {
	l, p := runningWorkflow(t)
	var got []string
	for _, v := range l.view[p.id] {
		if strings.HasPrefix(v.key, "p:") {
			var props struct {
				Part json.RawMessage `json:"part"`
			}
			if err := json.Unmarshal(v.event.Properties, &props); err != nil {
				t.Fatal(err)
			}
			got = append(got, partAgents(t, props.Part)...)
		}
	}
	if want := "agent-a/find:a/Find agent-b/find:b/Find"; strings.Join(got, " ") != want {
		t.Fatalf("agents = %q, want %q", got, want)
	}
	// A new turn drops the launch message from the view; a part of a message
	// the view no longer holds must not come back.
	l.clearViewLocked(p.id)
	l.system(p, workflowProgress("task_progress", "", workflowAgentRow("c", "find:c", "start")))
	if len(l.view[p.id]) != 0 {
		t.Fatalf("stale workflow part republished: %+v", l.view[p.id])
	}
	if l.status["agent-c"].Status != db.StatusBusy {
		t.Fatal("agent started after a new turn is not tracked")
	}
}

const (
	testRun        = "wf_1"
	workflowPrompt = `{"type":"user","uuid":"u","timestamp":"2026-10-05T10:01:0%s.000Z","message":{"role":"user","content":"[Workflow harness — computed task] same for all"}}` + "\n"
)

func writeWorkflowAgent(t *testing.T, dir, id, meta, second string) string {
	t.Helper()
	path := filepath.Join(dir, "agent-"+id+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Replace(workflowPrompt, "%s", second, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if meta != "" {
		if err := os.WriteFile(filepath.Join(dir, "agent-"+id+".meta.json"), []byte(meta), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// workflowHistory is a parent whose Workflow call launched run wf_1.
func workflowHistory(t *testing.T) (config, runDir string) {
	t.Helper()
	config = t.TempDir()
	project := filepath.Join(config, "projects", "-work")
	runDir = filepath.Join(project, "root", "subagents", "workflows", testRun)
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	parent := `{"type":"user","uuid":"ask","timestamp":"2026-10-05T10:00:00.000Z","message":{"role":"user","content":"audit"}}
{"type":"assistant","uuid":"l","timestamp":"2026-10-05T10:00:01.000Z","message":{"id":"launch","role":"assistant","content":[{"type":"tool_use","id":"wf-call","name":"Workflow","input":{}}]}}
{"type":"user","uuid":"r","timestamp":"2026-10-05T10:00:02.000Z","toolUseResult":{"status":"async_launched","runId":"wf_1"},"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"wf-call","content":"launched"}]}}
{"type":"user","uuid":"s","timestamp":"2026-10-05T10:00:03.000Z","toolUseResult":"plain text","message":{"role":"user","content":"thanks"}}
`
	if err := os.WriteFile(filepath.Join(project, "root.jsonl"), []byte(parent), 0o600); err != nil {
		t.Fatal(err)
	}
	return config, runDir
}

func TestWorkflowJournalIsNotASession(t *testing.T) {
	config, runDir := workflowHistory(t)
	x := openSynced(t, config)
	writeWorkflowAgent(t, runDir, "a", `{"description":"find:a","workflowPhase":"Find"}`, "1")
	journal := filepath.Join(runDir, "journal.jsonl")
	if err := os.WriteFile(journal, []byte(`{"type":"launched"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{journal, runDir} {
		if err := x.syncChanges(t.Context(), []string{change}); err != nil {
			t.Fatal(err)
		}
		if e, err := x.get(t.Context(), "journal"); err != nil || e != nil {
			t.Fatalf("change %s indexed the workflow journal: %+v %v", change, e, err)
		}
	}
	if e, err := x.get(t.Context(), "agent-a"); err != nil || e == nil {
		t.Fatalf("workflow agent missing: %v", err)
	}
}

func TestWorkflowHistoryNamesAgentsAndRefreshesParent(t *testing.T) {
	config, runDir := workflowHistory(t)
	writeWorkflowAgent(t, runDir, "a", `{"description":"find:a","workflowPhase":"Find"}`, "1")
	x := openSynced(t, config)
	h := &HistoryReader{index: x}
	read := func(cursor string) (*db.HistorySnapshot, string, []string) {
		t.Helper()
		snapshot, next, err := h.Delta(t.Context(), "root", cursor)
		if err != nil {
			t.Fatal(err)
		}
		var agents []string
		for _, part := range snapshot.Parts {
			agents = append(agents, partAgents(t, part.Data)...)
		}
		return snapshot, next, agents
	}
	child, err := x.get(t.Context(), "agent-a")
	if err != nil || child == nil || child.Title != "find:a" {
		t.Fatalf("workflow agent title: %+v %v", child, err)
	}
	first, cursor, agents := read("")
	if strings.Join(agents, " ") != "agent-a/find:a/Find" {
		t.Fatalf("agents = %q", agents)
	}

	// A later phase starts agents without touching the parent transcript: its
	// version must move and its cursor must not skip the launch message.
	writeWorkflowAgent(t, runDir, "b", `{"description":"verify:b","workflowPhase":"Verify"}`, "2")
	if err := x.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	second, _, agents := read(cursor)
	if first.Version == second.Version || strings.Join(agents, " ") != "agent-a/find:a/Find agent-b/verify:b/Verify" {
		t.Fatalf("versions %q -> %q, agents = %q", first.Version, second.Version, agents)
	}
	if _, version, _, err := h.Head(t.Context(), "root"); err != nil || version != second.Version {
		t.Fatalf("head version %q, want %q (%v)", version, second.Version, err)
	}
}

func TestWorkflowAgentWithoutMetadataKeepsPromptTitle(t *testing.T) {
	config, runDir := workflowHistory(t)
	path := writeWorkflowAgent(t, runDir, "a", "", "1")
	x := openSynced(t, config)
	e, err := x.get(t.Context(), "agent-a")
	if err != nil || !strings.HasPrefix(e.Title, "[Workflow harness") {
		t.Fatalf("title without metadata: %+v %v", e, err)
	}
	// The sidecar can be written after the transcript.
	meta := strings.TrimSuffix(path, ".jsonl") + ".meta.json"
	if err := os.WriteFile(meta, []byte(`{"description":"find:a","workflowPhase":"Find"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := x.syncChanges(t.Context(), []string{meta}); err != nil {
		t.Fatal(err)
	}
	if e, err = x.get(t.Context(), "agent-a"); err != nil || e.Title != "find:a" {
		t.Fatalf("title after metadata: %+v %v", e, err)
	}
}

// An agent with a result schema ends on a StructuredOutput call; Claude writes
// no further turn after accepting it.
func TestWorkflowAgentStructuredOutputEndsItsTurn(t *testing.T) {
	const call = `{"type":"assistant","message":{"id":"m","stop_reason":"tool_use","content":[{"type":"tool_use","id":"out","name":"StructuredOutput","input":{}}]}}` + "\n"
	for name, tc := range map[string]struct {
		tail string
		want db.SessionStatus
	}{
		"accepted": {`{"type":"user","uuid":"r","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"out","content":"Structured output provided successfully"}]}}` + "\n", db.StatusDone},
		"rejected": {`{"type":"user","uuid":"r","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"out","is_error":true,"content":"schema mismatch"}]}}` + "\n", db.StatusBusy},
		"pending":  {"", db.StatusBusy},
	} {
		t.Run(name, func(t *testing.T) {
			config, runDir := workflowHistory(t)
			path := writeWorkflowAgent(t, runDir, "a", `{"description":"find:a"}`, "1")
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteString(call + tc.tail); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			e, err := openSynced(t, config).get(t.Context(), "agent-a")
			if err != nil || db.SessionStatus(e.Inferred) != tc.want {
				t.Fatalf("status %+v, want %q (%v)", e, tc.want, err)
			}
		})
	}
}
