package owned

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

func taskPart(id, state string) db.Part {
	return db.Part{ID: id, MessageID: "message", SessionID: "native", Data: json.RawMessage(`{"type":"tool","tool":"task","state":` + state + `}`)}
}

func taskSession(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	var part struct {
		State struct {
			Metadata map[string]any `json:"metadata"`
		} `json:"state"`
	}
	if err := json.Unmarshal(raw, &part); err != nil {
		t.Fatal(err)
	}
	return part.State.Metadata[TaskSessionField]
}

func TestStoredTaskPartsNameChildrenByOcmanID(t *testing.T) {
	a, p, store := fixture(t)
	p.rows = append(p.rows, db.Session{ID: "ses_child", ParentID: "native", Directory: "/repo"}, db.Session{ID: "claude-child", ParentID: "native", Directory: "/repo"})
	publish(t, a, p.rows...)
	ids := map[string]string{}
	for _, native := range []string{"native", "ses_child", "claude-child"} {
		row, err := store.FindBinding(t.Context(), a.binding(native))
		if err != nil {
			t.Fatal(err)
		}
		ids[native] = row.ID
	}
	ingest(t, a, &db.HistorySnapshot{Session: p.rows[0], Messages: []db.Message{{ID: "message", SessionID: "native", Data: json.RawMessage(`{"role":"assistant"}`)}}, Parts: []db.Part{
		taskPart("output", `{"output":"done\ntask_id: ses_child (for resuming)"}`),
		taskPart("metadata", `{"metadata":{"sessionId":"claude-child"}}`),
		taskPart("unbound", `{"input":{"task_id":"ses_unknown"}}`),
		taskPart("foreign", `{"input":{"task_id":"ocm_00000000-0000-4000-8000-0000000000ff"},"metadata":{"ocmanSessionId":"ocm_00000000-0000-4000-8000-0000000000ff"}}`),
		taskPart("resumed", `{"input":{"task_id":"`+ids["claude-child"]+`"}}`),
		{ID: "text", MessageID: "message", SessionID: "native", Data: json.RawMessage(`{"type":"text","text":"task_id: ses_child","metadata":{"sessionId":"ses_child"}}`)},
	}})
	detail, err := a.Session(t.Context(), ids["native"], 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	// An Ocman reference written by the model is checked like a native one:
	// an unknown ID is dropped, a bound child's ID is kept.
	want := map[string]any{"output": ids["ses_child"], "metadata": ids["claude-child"], "unbound": nil, "foreign": nil, "resumed": ids["claude-child"]}
	for _, part := range detail.Parts {
		if part.ID == "text" {
			if bytes.Contains(part.Data, []byte(TaskSessionField)) {
				t.Fatalf("non-task part gained a child reference: %s", part.Data)
			}
			continue
		}
		if got := taskSession(t, part.Data); got != want[part.ID] {
			t.Fatalf("%s: child %v, want %v (%s)", part.ID, got, want[part.ID], part.Data)
		}
		if got := taskSession(t, part.Data); got != nil && !sessioncatalog.IsID(got.(string)) {
			t.Fatalf("%s exposed a non-Ocman child: %v", part.ID, got)
		}
	}
}

// taskState keeps the platforms' reference priority, ported from the browser
// when it stopped reading native child IDs: the spawned ID in the output wins
// over the resume hint in the input, then metadata keys in order.
func TestTaskStateReferencePriority(t *testing.T) {
	for name, tc := range map[string]struct{ state, want string }{
		"output text beats stale input": {`{"input":{"task_id":"ses_old"},"output":"x\ntask_id: ses_new (for resuming)"}`, "ses_new"},
		"structured output":             {`{"input":{"task_id":"ses_old"},"output":{"task_id":"ses_new"}}`, "ses_new"},
		"input when output names none":  {`{"input":{"task_id":"ses_in"},"output":"no reference"}`, "ses_in"},
		"metadata key order":            {`{"metadata":{"task_id":"third","taskId":"second","sessionId":"first"}}`, "first"},
		"empty strings ignored":         {`{"input":{"task_id":""},"metadata":{"sessionId":"","taskId":"second"}}`, "second"},
		"no reference":                  {`{"output":"done"}`, ""},
	} {
		var part map[string]any
		if err := json.Unmarshal([]byte(`{"type":"tool","tool":"task","state":`+tc.state+`}`), &part); err != nil {
			t.Fatal(err)
		}
		if state, got := taskState(part); state == nil || got != tc.want {
			t.Errorf("%s: reference %q, want %q", name, got, tc.want)
		}
	}
	if state, _ := taskState(map[string]any{"type": "tool", "tool": "bash", "state": map[string]any{}}); state != nil {
		t.Error("non-task tool treated as a task")
	}
}

func TestLiveTaskPartEventsNameChildrenByOcmanID(t *testing.T) {
	a, p, store := fixture(t)
	p.rows = append(p.rows, db.Session{ID: "ses_child", ParentID: "native", Directory: "/repo"})
	publish(t, a, p.rows...)
	child, err := store.FindBinding(t.Context(), a.binding("ses_child"))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	writer := a.SessionEventWriter(t.Context(), &out)
	for _, event := range []string{
		`{"type":"message.part.updated","properties":{"part":{"id":"p","sessionID":"native","type":"tool","tool":"task","state":{"output":"task_id: ses_child"}}}}`,
		`{"payload":{"type":"message.part.updated","properties":{"part":{"id":"q","sessionID":"native","type":"tool","tool":"Task","state":{"input":{"task_id":"ses_child"}}}}}}`,
	} {
		if _, err := fmt.Fprintf(writer, "data: %s\n\n", event); err != nil {
			t.Fatal(err)
		}
	}
	frames := strings.Split(strings.TrimSpace(out.String()), "\n\n")
	if len(frames) != 2 {
		t.Fatalf("frames: %q", out.String())
	}
	for _, frame := range frames {
		var event map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(frame, "data: ")), &event); err != nil {
			t.Fatal(err)
		}
		if payload := nested(event, "payload"); payload != nil {
			event = payload
		}
		part := nested(nested(event, "properties"), "part")
		state, _ := taskState(part)
		if part["sessionID"] != mustBinding(t, store, a, "native") || nested(state, "metadata")[TaskSessionField] != child.ID {
			t.Fatalf("live task part kept native addressing: %s", frame)
		}
	}
}

func mustBinding(t *testing.T, store *sessioncatalog.Store, a *Adapter, native string) string {
	t.Helper()
	row, err := store.FindBinding(t.Context(), a.binding(native))
	if err != nil {
		t.Fatal(err)
	}
	return row.ID
}

func TestWorkflowPartsNameAgentsByOcmanID(t *testing.T) {
	a, p, store := fixture(t)
	p.rows = append(p.rows, db.Session{ID: "agent-a", ParentID: "native", Directory: "/repo"})
	publish(t, a, p.rows...)
	want := mustBinding(t, store, a, "agent-a")
	const part = `{"id":"p","sessionID":"native","type":"tool","tool":"workflow","state":{"metadata":{"workflowAgents":[{"sessionId":"agent-a","label":"find:a"},{"sessionId":"agent-unbound","label":"find:b","ocmanSessionId":"ocm_stale"},"junk"]}}}`
	check := func(source string, raw []byte) {
		t.Helper()
		var got struct {
			State struct {
				Metadata struct {
					Agents []any `json:"workflowAgents"`
				} `json:"metadata"`
			} `json:"state"`
		}
		if err := json.Unmarshal(raw, &got); err != nil || len(got.State.Metadata.Agents) != 3 {
			t.Fatalf("%s: %v %s", source, err, raw)
		}
		bound, _ := got.State.Metadata.Agents[0].(map[string]any)
		unbound, _ := got.State.Metadata.Agents[1].(map[string]any)
		if bound[TaskSessionField] != want || unbound[TaskSessionField] != nil {
			t.Fatalf("%s: agents %s, want %s then none", source, raw, want)
		}
	}
	parts := []db.Part{{ID: "p", Data: json.RawMessage(part)}}
	if err := a.projectTaskParts(t.Context(), a.catalogSource(), parts); err != nil {
		t.Fatal(err)
	}
	check("stored", parts[0].Data)
	raw, err := a.projectTaskEvent(t.Context(), []byte(`{"type":"message.part.updated","properties":{"part":`+part+`}}`))
	if err != nil {
		t.Fatal(err)
	}
	var event struct {
		Properties struct {
			Part json.RawMessage `json:"part"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &event); err != nil {
		t.Fatal(err)
	}
	check("live", event.Properties.Part)
}
