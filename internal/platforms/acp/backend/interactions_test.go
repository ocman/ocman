package acpbackend

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func testInteractionTurn(t *testing.T) (*backend, *session) {
	t.Helper()
	opts := testOptions(t)
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	ctx, cancel := context.WithCancel(b.ctx)
	t.Cleanup(cancel)
	s := &session{id: fakeID, dir: opts.Dir, status: db.StatusBusy, turn: &turn{ctx: ctx, cancel: cancel}}
	b.sessions[fakeID] = s
	return b, s
}

func startCallback[T any](t *testing.T, run func() (T, error)) func() T {
	t.Helper()
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	finished := make(chan struct{})
	t.Cleanup(func() { <-finished })
	go func() {
		defer close(finished)
		value, err := run()
		done <- result{value, err}
	}()
	return func() T {
		t.Helper()
		select {
		case r := <-done:
			if r.err != nil {
				t.Fatal(r.err)
			}
			return r.value
		case <-time.After(5 * time.Second):
			t.Fatal("ACP callback did not resolve")
			var zero T
			return zero
		}
	}
}

func TestPermissionDecisionsFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name          string
		options       []acp.PermissionOption
		selected      acp.PermissionOptionId
		missingAllow  bool
		cancelRequest bool
	}{
		{name: "reject selects native deny", options: []acp.PermissionOption{{OptionId: "deny", Kind: acp.PermissionOptionKindRejectOnce}}, selected: "deny"},
		{name: "native persistent approval is never selected", options: []acp.PermissionOption{{OptionId: "always", Kind: acp.PermissionOptionKindAllowAlways}}, missingAllow: true},
		{name: "native cancellation clears the prompt", cancelRequest: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, s := testInteractionTurn(t)
			ctx, cancel := context.WithCancel(s.turn.ctx)
			defer cancel()
			req := acp.RequestPermissionRequest{SessionId: fakeID, Options: tc.options, ToolCall: acp.ToolCallUpdate{
				ToolCallId: "tool-1", Kind: acp.PatchSet(acp.ToolKindExecute), RawInput: acp.PatchSet(json.RawMessage(`{"command":42,"ocmanPreflight":true}`)),
			}}
			answer := startCallback(t, func() (acp.RequestPermissionResponse, error) { return b.permission(ctx, s, req) })
			id := waitPrompt(t, b, false)["id"].(string)
			var prompts []platforms.LivePrompt
			call(t, b, http.MethodGet, "/permissions?sessionID="+foreignID, "", 200, &prompts)
			if len(prompts) != 0 {
				t.Fatalf("foreign session got prompts: %+v", prompts)
			}
			call(t, b, http.MethodGet, "/permissions?sessionID="+fakeID, "", 200, &prompts)
			if len(prompts) != 1 || prompts[0]["id"] != id || prompts[0]["permission"] != "acp_tool" {
				t.Fatalf("pending permission = %+v", prompts)
			}
			metadata := prompts[0]["metadata"].(map[string]any)
			if _, present := metadata["ocmanPreflight"]; present {
				t.Fatalf("native raw input escaped into trusted metadata: %+v", metadata)
			}
			patterns := prompts[0]["patterns"].([]any)
			if len(patterns) != 1 || !ValidID(patterns[0].(string)) {
				t.Fatalf("unknown tool has a reusable permission pattern: %+v", patterns)
			}

			path := "/permissions/" + id + "/reply"
			call(t, b, http.MethodPost, "/questions/"+id+"/reply", `{}`, 404, nil)
			call(t, b, http.MethodPost, "/permissions/"+id+"/reject", `{}`, 501, nil)
			call(t, b, http.MethodPost, path, `{`, 400, nil)
			call(t, b, http.MethodPost, path, `{"Reply":"unexpected"}`, 400, nil)
			call(t, b, http.MethodPost, path, `{"Reply":"reject","SessionID":"`+foreignID+`"}`, 404, nil)
			call(t, b, http.MethodPost, path, `{"Reply":"reject","PermissionID":"not-this-prompt"}`, 404, nil)
			if tc.missingAllow {
				call(t, b, http.MethodPost, path, `{"Reply":"once"}`, 501, nil)
			}
			if len(b.pending(fakeID, false)) != 1 {
				t.Fatal("invalid replies removed the permission")
			}
			decision := "reject"
			if tc.cancelRequest {
				decision = "cancelled"
				cancel()
			} else {
				call(t, b, http.MethodPost, path, `{"Reply":"reject","SessionID":"`+fakeID+`","PermissionID":"`+id+`"}`, 204, nil)
			}
			outcome := answer().Outcome
			if tc.selected != "" {
				if outcome.Selected == nil || outcome.Selected.OptionId != tc.selected {
					t.Fatalf("native deny outcome = %+v", outcome)
				}
			} else if outcome.Cancelled == nil {
				t.Fatalf("expected native cancellation, got %+v", outcome)
			}
			assertPromptResolved(t, b, false, id, "permission.replied", decision)
			call(t, b, http.MethodPost, path, `{"Reply":"reject"}`, 404, nil)
		})
	}
}

func assertPromptResolved(t *testing.T, b *backend, question bool, id, eventType, reply string) {
	t.Helper()
	path := "/permissions"
	if question {
		path = "/questions"
	}
	var pending []platforms.LivePrompt
	call(t, b, http.MethodGet, path, "", 200, &pending)
	if pending == nil || len(pending) != 0 {
		t.Fatalf("resolved prompt still present: %+v", pending)
	}
	var snapshot providerprotocol.Snapshot
	call(t, b, http.MethodGet, "/sessions/"+fakeID+"/snapshot", "", 200, &snapshot)
	for _, ev := range snapshot.Events {
		if ev.Type == "permission.asked" || ev.Type == "question.asked" {
			t.Fatalf("snapshot still includes resolved prompt: %+v", ev)
		}
	}
	// Read the replay through the supervisor after both ask and resolution have been applied.
	frames := replay(t, b)
	for _, ev := range frames {
		if ev.Type != eventType {
			continue
		}
		var properties struct{ RequestID, SessionID, Reply string }
		if err := json.Unmarshal(ev.Properties, &properties); err != nil {
			t.Fatal(err)
		}
		if properties.RequestID == id && properties.SessionID == fakeID && properties.Reply == reply {
			return
		}
	}
	t.Fatalf("no durable %s event for %s among %+v", eventType, id, frames)
}

func replay(t *testing.T, b *backend) []providerprotocol.Event {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // The handler writes the committed batch before waiting for more events.
	w := httptest.NewRecorder()
	b.serveHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/events", nil))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("event stream: %d %s", w.Code, w.Body)
	}
	var events []providerprotocol.Event
	for line := range strings.SplitSeq(w.Body.String(), "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			var ev providerprotocol.Event
			if err := json.Unmarshal([]byte(data), &ev); err != nil {
				t.Fatalf("decode replay event: %v", err)
			}
			events = append(events, ev)
		}
	}
	return events
}

func TestElicitationMapsOrderedAnswersAndDeclines(t *testing.T) {
	b, s := testInteractionTurn(t)
	req := acpexec.ElicitationRequest{SessionID: fakeID, ToolCallID: "form-tool", Form: &acpexec.ElicitationForm{
		RequestedSchema: json.RawMessage(`{"required":["branch","label","target"],"properties":{
			"target":{"type":"string","oneOf":[{"const":"dev","title":"Development"},{"const":"prod"}]},
			"branch":{"type":"string","enum":["main","next"]},
			"label":{"type":"string","title":"Release label","description":"Name this release"},
			"notes":{"type":"string"}}}`),
	}}
	answer := startCallback(t, func() (acp.CreateElicitationResponse, error) { return b.elicit(s.turn.ctx, s, req) })
	id := waitPrompt(t, b, true)["id"].(string)
	var pending []struct {
		Questions []struct {
			Question, Header string
			Custom           bool
			Options          []struct{ Label string }
		}
		Tool struct{ CallID string }
	}
	call(t, b, http.MethodGet, "/questions?sessionID="+fakeID, "", 200, &pending)
	if len(pending) != 1 || pending[0].Tool.CallID != "form-tool" {
		t.Fatalf("pending form = %+v", pending)
	}
	fields := pending[0].Questions
	if len(fields) != 4 || fields[0].Question != "branch" || len(fields[0].Options) != 2 || fields[0].Options[1].Label != "next" ||
		fields[1].Question != "Release label: Name this release" || fields[1].Header != "Release label" || !fields[1].Custom ||
		fields[2].Question != "notes" || !fields[2].Custom || len(fields[2].Options) != 0 || len(fields[3].Options) != 2 || fields[3].Options[0].Label != "Development" || fields[3].Options[1].Label != "prod" {
		t.Fatalf("form fields = %+v", fields)
	}
	path := "/questions/" + id
	call(t, b, http.MethodPost, path+"/reply", `{`, 400, nil)
	call(t, b, http.MethodPost, path+"/reply", `{"Answers":[["main"]]}`, 400, nil)
	call(t, b, http.MethodPost, path+"/reply", `{"Answers":[["main","next"],["v1"],[],["Development"]]}`, 400, nil)
	call(t, b, http.MethodPost, path+"/reply", `{"Answers":[["next"],["v1"],[],["Development"]]}`, 204, nil)
	if got := answer(); got.Accept == nil || !maps.Equal(acceptedContent(t, got.Accept), map[string]any{"branch": "next", "label": "v1", "target": "dev"}) {
		t.Fatalf("native form result = %+v", got.Accept)
	}
	assertPromptResolved(t, b, true, id, "question.replied", "")

	answer = startCallback(t, func() (acp.CreateElicitationResponse, error) { return b.elicit(s.turn.ctx, s, req) })
	id = waitPrompt(t, b, true)["id"].(string)
	path = "/questions/" + id + "/reject"
	call(t, b, http.MethodPost, path, `{`, 400, nil)
	call(t, b, http.MethodPost, path, `{"SessionID":"`+fakeID+`","RequestID":"`+id+`"}`, 204, nil)
	if got := answer(); got.Decline == nil || got.Decline.Action != "decline" {
		t.Fatalf("native decline = %+v", got)
	}
	assertPromptResolved(t, b, true, id, "question.rejected", "")
}

func TestElicitationCancelsUnsupportedSchemasAndForeignSessions(t *testing.T) {
	b, s := testInteractionTurn(t)
	for _, tc := range []struct {
		name, id string
		form     *acpexec.ElicitationForm
	}{
		{"no form", fakeID, nil},
		{"no fields", fakeID, testForm(`{"properties":{}}`)},
		{"unknown required field", fakeID, testForm(`{"properties":{"choice":{"type":"string"}},"required":["missing"]}`)},
		{"numeric value", fakeID, testForm(`{"properties":{"choice":{"type":"number"}}}`)},
		{"formatted value", fakeID, testForm(`{"properties":{"choice":{"type":"string","format":"password"}}}`)},
		{"boolean choices", fakeID, testForm(`{"properties":{"choice":{"type":"boolean","enum":["true"]}}}`)},
		{"competing choice lists", fakeID, testForm(`{"properties":{"choice":{"type":"string","enum":["a"],"oneOf":[{"const":"b"}]}}}`)},
		{"duplicate display labels", fakeID, testForm(`{"properties":{"choice":{"type":"string","oneOf":[{"const":"a","title":"Same"},{"const":"b","title":"Same"}]}}}`)},
		{"foreign session", foreignID, testForm(`{"properties":{"choice":{"type":"string"}}}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			got, err := b.elicit(ctx, s, acpexec.ElicitationRequest{SessionID: acp.SessionId(tc.id), Form: tc.form})
			if err != nil || got.Cancel == nil || got.Cancel.Action != "cancel" || ctx.Err() != nil {
				t.Fatalf("expected immediate native cancellation, got %+v, %v", got, err)
			}
			var snapshot providerprotocol.Snapshot
			call(t, b, http.MethodGet, "/sessions/"+fakeID+"/snapshot", "", 200, &snapshot)
			if snapshot.Cursor != 0 {
				t.Fatalf("invalid elicitation published events: %+v", snapshot)
			}
		})
	}
}

func testForm(schemaJSON string) *acpexec.ElicitationForm {
	return &acpexec.ElicitationForm{RequestedSchema: json.RawMessage(schemaJSON)}
}

// acceptedContent returns the accepted form values as plain JSON values.
func acceptedContent(t *testing.T, accept *acp.CreateElicitationAccept) map[string]any {
	t.Helper()
	raw, err := json.Marshal(accept.Content)
	if err != nil {
		t.Fatal(err)
	}
	var content map[string]any
	if err := json.Unmarshal(raw, &content); err != nil {
		t.Fatal(err)
	}
	return content
}
