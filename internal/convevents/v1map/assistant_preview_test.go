package v1map

import (
	"encoding/json"
	"strconv"
	"testing"
)

func TestAssistantPreviewIgnoresFollowupBootstrap(t *testing.T) {
	p := AssistantPreview{SessionID: "s", PreviousMessages: map[string]struct{}{"old": {}}, MaxBytes: 64}
	for _, data := range []string{
		`{"type":"message.updated","properties":{"info":{"id":"previous-prompt","role":"user","sessionID":"s"}}}`,
		`{"type":"message.updated","properties":{"info":{"id":"old","role":"assistant","sessionID":"s"}}}`,
		`{"type":"session.idle","properties":{"sessionID":"s"}}`,
	} {
		if id, text, done := p.Apply(ParseFrame([]byte(": ocman.snapshot\ndata: " + data + "\n\n"))); id != "" || text != "" || done {
			t.Fatalf("bootstrap reached preview: %q %q done=%v", id, text, done)
		}
	}
	p.Apply(Frame{Data: json.RawMessage(`{"type":"message.updated","properties":{"info":{"id":"new-prompt","role":"user","sessionID":"s"}}}`)})
	id, text, done := p.Apply(Frame{Data: json.RawMessage(`{"type":"message.updated","properties":{"info":{"id":"new","role":"assistant","sessionID":"s"},"parts":[{"id":"p","type":"text","text":"new answer"}]}}`)})
	if id != "new" || text != "new answer" || done {
		t.Fatalf("new turn did not stream: %q %q done=%v", id, text, done)
	}
}

func TestAssistantPreviewRequiresLiveVisibleAnchors(t *testing.T) {
	p := AssistantPreview{SessionID: "s", PreviousMessages: map[string]struct{}{"old": {}}, MaxBytes: 5}
	for _, tc := range []struct {
		name, frame, text string
		done              bool
	}{
		{name: "old message", frame: `{"type":"message.updated","properties":{"info":{"id":"old","role":"assistant","sessionID":"s"},"parts":[{"id":"p","type":"text","text":"old"}]}}`},
		{name: "user message", frame: `{"type":"message.updated","properties":{"info":{"id":"user","role":"user","sessionID":"s"},"parts":[{"id":"p","type":"text","text":"user"}]}}`},
		{name: "unknown role", frame: `{"type":"message.updated","properties":{"info":{"id":"a","sessionID":"s"},"parts":[{"id":"p","type":"text","text":"raw"}]}}`},
		{name: "acknowledged", frame: `{"type":"message.updated","acknowledged":true,"properties":{"info":{"id":"a","role":"assistant","sessionID":"s"},"parts":[{"id":"p","type":"text","text":"replay"}]}}`},
		{name: "valid message", frame: `{"type":"message.updated","properties":{"info":{"id":"a","role":"assistant","sessionID":"s"}}}`},
		{name: "unanchored delta", frame: `{"type":"message.part.delta","properties":{"messageID":"a","partID":"p","sessionID":"s","field":"text","delta":"lost"}}`},
		{name: "ignored text", frame: `{"type":"message.part.updated","properties":{"part":{"id":"i","messageID":"a","sessionID":"s","type":"text","ignored":true,"text":"skip"}}}`},
		{name: "visible text", frame: `{"type":"message.part.updated","properties":{"part":{"id":"p","messageID":"a","sessionID":"s","type":"text","text":"yo"}}}`, text: "yo"},
		{name: "tool delta", frame: `{"type":"message.part.delta","properties":{"messageID":"a","partID":"p","sessionID":"s","field":"state.output","delta":"no"}}`},
		{name: "delta", frame: `{"type":"message.part.delta","properties":{"messageID":"a","partID":"p","sessionID":"s","field":"text","delta":"!"}}`, text: "yo!"},
		{name: "stale snapshot", frame: `{"type":"message.part.updated","properties":{"part":{"id":"p","messageID":"a","sessionID":"s","type":"text","text":"yo"}}}`},
		{name: "over cap", frame: `{"type":"message.part.delta","properties":{"messageID":"a","partID":"p","sessionID":"s","field":"text","delta":"..."}}`},
		{name: "foreign idle", frame: `{"type":"session.idle","properties":{"sessionID":"other"}}`},
		{name: "owned idle", frame: `{"type":"session.idle","properties":{"sessionID":"s"}}`, done: true},
		{name: "next user prompt", frame: `{"type":"message.updated","properties":{"info":{"id":"next","role":"user","sessionID":"s"}}}`, done: true},
	} {
		id, text, done := p.Apply(Frame{Data: json.RawMessage(tc.frame)})
		if text != tc.text || done != tc.done || (tc.text != "" && id != "a") || (tc.text == "" && id != "") {
			t.Fatalf("%s: got %q %q done=%v", tc.name, id, text, done)
		}
	}
}

func TestAssistantPreviewReportsToolCallsWithoutArguments(t *testing.T) {
	var calls []ToolCall
	p := AssistantPreview{SessionID: "s", PreviousMessages: map[string]struct{}{"old": {}}, MaxBytes: 5, Tool: func(c ToolCall) { calls = append(calls, c) }}
	message := func(id, role string) string {
		return `{"type":"message.updated","properties":{"info":{"id":"` + id + `","role":"` + role + `","sessionID":"s"}}}`
	}
	tool := func(message, session, id, state string) string {
		return `{"type":"message.part.updated","properties":{"part":{"id":"` + id + `","messageID":"` + message + `","sessionID":"` + session + `","type":"tool","tool":"bash","state":` + state + `}}}`
	}
	running := `{"status":"running","title":"cat secret","input":{"command":"cat secret","description":"Look around"},"time":{"start":10}}`
	completed := `{"status":"completed","input":{"intent":"Look around"},"output":"secret","time":{"start":10,"end":20}}`
	want := ToolCall{MessageID: "a", PartID: "t1", Tool: "bash", Description: "Look around", Status: "running", StartedAt: 10}
	done := want
	done.Status, done.EndedAt = "completed", 20
	for _, tc := range []struct {
		name, frame string
		want        *ToolCall
	}{
		{"before any message", tool("a", "s", "t1", running), nil},
		{"message", message("a", "assistant"), nil},
		{"earlier turn", tool("old", "s", "t0", running), nil},
		{"subagent", tool("a", "child", "t2", running), nil},
		{"started", tool("a", "s", "t1", running), &want},
		{"unchanged", tool("a", "s", "t1", running), nil},
		{"next message", message("b", "assistant"), nil},
		{"late result", tool("a", "s", "t1", completed), &done},
		{"stale update", tool("a", "s", "t1", running), nil},
		{"new call of an earlier message", tool("a", "s", "t3", running), nil},
		{"undescribed failure", tool("b", "s", "t4", `{"status":"error","title":"rm x","input":{"command":"rm x"},"error":"secret"}`),
			&ToolCall{MessageID: "b", PartID: "t4", Tool: "bash", Status: "error"}},
	} {
		calls = nil
		if id, text, end := p.Apply(Frame{Data: json.RawMessage(tc.frame)}); id != "" || text != "" || end {
			t.Fatalf("%s: became text %q %q %v", tc.name, id, text, end)
		}
		if tc.want == nil && len(calls) != 0 || tc.want != nil && (len(calls) != 1 || calls[0] != *tc.want) {
			t.Fatalf("%s: got %+v", tc.name, calls)
		}
	}
	calls = nil
	for i := range maxPreviewTools + 10 {
		p.Apply(Frame{Data: json.RawMessage(tool("b", "s", "many"+strconv.Itoa(i), running))})
	}
	if len(p.tools) != maxPreviewTools {
		t.Fatalf("remembers %d calls", len(p.tools))
	}
}
