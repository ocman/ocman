package claudeprovider

import (
	"encoding/json"
	"fmt"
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

// The host can exit while its workflow runs, with the parent idle or in a later
// turn. Nothing else ends the agents, and an active one blocks draining.
func TestWorkflowAgentsSettleWhenHostExits(t *testing.T) {
	for _, busy := range []bool{false, true} {
		t.Run(fmt.Sprintf("parent busy=%v", busy), func(t *testing.T) {
			fastRetries(t)
			gate := filepath.Join(t.TempDir(), "exit")
			out := func(message string) string { return `{"direction":"stdout","message":` + message + "}\n" }
			system := func(event string) string { return out(`{"type":"system",` + event[1:]) }
			rows := `{"direction":"stdin","message":{"type":"user"}}` + "\n" + out(workflowCall) + system(workflowStart) +
				system(string(workflowProgress("task_progress", "", workflowAgentRow("a", "find:a", "start")))) +
				out(`{"type":"result","subtype":"success"}`)
			if busy {
				rows += `{"direction":"stdin","message":{"type":"user"}}` + "\n"
			}
			rows += fmt.Sprintf(`{"direction":"wait","message":%q}`+"\n", gate)
			h := startLive(t, writeFixture(t, rows), nil)
			id := h.create(t)
			h.send(t, id, "first")
			waitFor(t, "foreground idle", func() bool { _, _, n := h.events.get(id); return n == 1 })
			if busy {
				h.send(t, id, "next")
			}
			if !h.supervisorActive("agent-a") {
				t.Fatal("agent did not outlive the launching turn")
			}
			h.live.mu.Lock()
			p := h.live.procs[id]
			h.live.mu.Unlock()
			if err := p.cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "agent released", func() bool { return !h.supervisorActive("agent-a") })
			h.live.mu.Lock()
			got := h.live.status["agent-a"].Status
			h.live.mu.Unlock()
			if got != db.StatusInterrupted {
				t.Fatalf("agent = %q after its host exited", got)
			}
			waitFor(t, "supervisor can drain", func() bool { return drainIdle(t, h) })
		})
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

// The sidecar can arrive or change after the transcript was indexed. Directory
// notifications (macOS) and the sweep never name it.
func TestWorkflowSidecarChangesRefreshUnchangedTranscript(t *testing.T) {
	for name, notify := range map[string]func(x *Index, meta string) error{
		"file event":      func(x *Index, meta string) error { return x.syncChanges(t.Context(), []string{meta}) },
		"directory event": func(x *Index, meta string) error { return x.syncChanges(t.Context(), []string{filepath.Dir(meta)}) },
		"sweep":           func(x *Index, _ string) error { return x.Sync(t.Context()) },
		"family": func(x *Index, _ string) error {
			_, err := (&HistoryReader{index: x}).Family(t.Context(), "root")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			config, runDir := workflowHistory(t)
			path := writeWorkflowAgent(t, runDir, "a", "", "1")
			x := openSynced(t, config)
			state := func() (title, parent, child string) {
				t.Helper()
				agent, err := x.get(t.Context(), "agent-a")
				if err != nil {
					t.Fatal(err)
				}
				root, err := x.get(t.Context(), "root")
				if err != nil {
					t.Fatal(err)
				}
				return agent.Title, historyVersion(root), historyVersion(agent)
			}
			title, parent, child := state()
			if !strings.HasPrefix(title, "[Workflow harness") {
				t.Fatalf("title without metadata: %q", title)
			}
			meta := strings.TrimSuffix(path, ".jsonl") + ".meta.json"
			for _, label := range []string{"find:a", "renamed"} {
				if err := os.WriteFile(meta, []byte(`{"description":"`+label+`","workflowPhase":"Find"}`), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := notify(x, meta); err != nil {
					t.Fatal(err)
				}
				gotTitle, gotParent, gotChild := state()
				if gotTitle != label || gotParent == parent || gotChild == child {
					t.Fatalf("title %q, parent %s -> %s, child %s -> %s", gotTitle, parent, gotParent, child, gotChild)
				}
				parent, child = gotParent, gotChild
			}
			parsed := x.parsed.Load()
			if err := x.Sync(t.Context()); err != nil || x.parsed.Load() != parsed {
				t.Fatalf("an unchanged sidecar reparsed %d transcripts (%v)", x.parsed.Load()-parsed, err)
			}
		})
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

// A finished agent whose end could not be written keeps its outcome and is
// retried, without waiting for its host to exit or another turn to settle it.
func TestWorkflowAgentEndIsRetried(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		want        db.SessionStatus
		exit        bool
	}{
		{"done, host stays", "done", db.StatusDone, false},
		{"error, host stays", "error", db.StatusError, false},
		{"done, host exits first", "done", db.StatusDone, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fastRetries(t)
			dir := t.TempDir()
			finish, exit := filepath.Join(dir, "finish"), filepath.Join(dir, "exit")
			out := func(message string) string { return `{"direction":"stdout","message":` + message + "}\n" }
			system := func(event string) string { return out(`{"type":"system",` + event[1:]) }
			wait := func(gate string) string { return fmt.Sprintf(`{"direction":"wait","message":%q}`+"\n", gate) }
			progress := func(state string) string {
				return system(string(workflowProgress("task_progress", "", workflowAgentRow("a", "find:a", state))))
			}
			// The follow-up turn clears the parent's list of children.
			rows := `{"direction":"stdin","message":{"type":"user"}}` + "\n" + out(workflowCall) + system(workflowStart) + progress("start") +
				out(`{"type":"result","subtype":"success"}`) + oneTurn + wait(finish) + progress(tc.state) +
				system(`{"subtype":"task_updated","task_id":"flow","patch":{"status":"killed"}}`) + wait(exit)
			h := startLive(t, writeFixture(t, rows), nil)
			id := h.create(t)
			h.send(t, id, "first")
			waitFor(t, "foreground idle", func() bool { _, _, n := h.events.get(id); return n == 1 })
			h.send(t, id, "next")
			waitFor(t, "followup idle", func() bool { _, _, n := h.events.get(id); return n == 2 })
			h.live.mu.Lock()
			p := h.live.procs[id]
			h.live.mu.Unlock()

			const child = "agent-a"
			restore := h.spoolDown(t, child)
			if err := os.WriteFile(finish, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "workflow end handled", func() bool {
				h.live.mu.Lock()
				defer h.live.mu.Unlock()
				_, pending := h.live.unsettled[child]
				return pending && len(p.tasks) == 0
			})
			if tc.exit {
				if err := p.cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
				waitFor(t, "host reaped", func() bool { return h.procs() == 0 })
			}
			if !h.supervisorActive(child) {
				t.Fatal("agent released before its end could be saved")
			}
			restore()
			waitFor(t, "agent released after recovery", func() bool { return !h.supervisorActive(child) })
			h.live.mu.Lock()
			got, parent, alive := h.live.status[child].Status, h.live.status[id].Status, h.live.procs[id] == p
			h.live.mu.Unlock()
			if got != tc.want || parent != db.StatusDone || alive == tc.exit {
				t.Fatalf("agent=%s want=%s parent=%s host alive=%v", got, tc.want, parent, alive)
			}
			waitFor(t, "supervisor can drain", func() bool { return drainIdle(t, h) })
			waitFor(t, "agent idle delivered", func() bool { _, _, n := h.events.get(child); return n > 0 })
			if _, _, idles := h.events.get(child); idles != 1 {
				t.Fatalf("agent went idle %d times, want once", idles)
			}
		})
	}
}

// Another path settling the parent must leave a pending child to its retry.
func TestParentSettlementKeepsPendingChildOutcome(t *testing.T) {
	l, p := runningWorkflow(t)
	l.unsettled["agent-a"] = settlement{db.StatusDone, l.accepted["agent-a"]}
	p.busy = false
	clear(p.tasks)
	l.settle(p.id, db.StatusError, l.accepted[p.id])
	if a, b := l.status["agent-a"].Status, l.status["agent-b"].Status; a != db.StatusBusy || b != db.StatusError {
		t.Fatalf("pending=%q (want untouched), other=%q (want error)", a, b)
	}
	// A second attempt would race the retry and publish a duplicate idle edge.
	l.finishSubagent("agent-a", db.StatusInterrupted)
	if got := l.status["agent-a"].Status; got != db.StatusBusy {
		t.Fatalf("a later end published %q beside the pending retry", got)
	}
}
