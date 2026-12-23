package acpexec

import (
	"encoding/json"
	"errors"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/ocman/ocman/internal/platforms"
)

func TestParseAndResolveElicitationSchema(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","required":["env"],"properties":{
		"env":{"type":"string","title":"Environment","description":"Target env","oneOf":[{"const":"prod","title":"Production"},{"const":"dev"}]},
		"confirm":{"type":"boolean","title":"Confirm"},
		"note":{"type":"string","title":"Note"}
	}}`)

	// Strict mode (Antigravity).
	fields, err := ParseElicitationSchema(schema, ElicitationParseOptions{StrictConstraints: true, MaxFields: 20})
	if err != nil || len(fields) != 3 {
		t.Fatalf("strict parse: %+v %v", fields, err)
	}
	fields[1].Options[0].Description = "Live production"
	qs := ElicitationV1Questions(fields, "Deploy?", true)
	if len(qs) != 3 || qs[1]["optional"] != false || qs[0]["optional"] != true {
		t.Fatalf("strict v1 questions: %+v", qs)
	}
	envOpts := qs[1]["options"].([]map[string]any)
	if envOpts[0]["description"] != "Live production" {
		t.Fatalf("option description was dropped: %+v", envOpts[0])
	}
	content, err := ResolveElicitationContent(fields, func(i int, _ ElicitationField) []string {
		return [][]string{{"true"}, {"Production"}, {}}[i]
	}, true)
	if err != nil || content["confirm"] != true || content["env"] != "prod" {
		t.Fatalf("strict resolve: %+v %v", content, err)
	}
	if _, ok := content["note"]; ok {
		t.Fatalf("skipped optional field should be omitted: %+v", content)
	}
	// Missing required field fails.
	if _, err := ResolveElicitationContent(fields, func(i int, _ ElicitationField) []string {
		return [][]string{{"true"}, {}, {}}[i]
	}, true); err == nil {
		t.Fatal("accepted missing required field")
	}

	// Strict rejects unknown constraints.
	for _, constraint := range []string{`"minLength":3`, `"x-future":true`} {
		constrained := json.RawMessage(`{"type":"object","properties":{"x":{"type":"string",` + constraint + `}}}`)
		if _, err := ParseElicitationSchema(constrained, ElicitationParseOptions{StrictConstraints: true, MaxFields: 20}); !errors.Is(err, platforms.ErrUnsupported) {
			t.Fatalf("expected ErrUnsupported for %s, got %v", constraint, err)
		}
	}

	// Codex mode rejects secret fields.
	secret := json.RawMessage(`{"type":"object","properties":{"tok":{"type":"string","_meta":{"codex":{"isSecret":true}}}}}`)
	if _, err := ParseElicitationSchema(secret, ElicitationParseOptions{RejectCodexSecret: true}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for secret field, got %v", err)
	}
}

func TestPermissionPropertiesAndSelection(t *testing.T) {
	req := acp.RequestPermissionRequest{
		ToolCall: acp.ToolCallUpdate{
			ToolCallId: "call-1",
			Kind:       acp.PatchSet(acp.ToolKindExecute),
			RawInput:   acp.PatchSet(json.RawMessage(`{"command":"echo hi","ocmanPreflight":true}`)),
		},
		Options: []acp.PermissionOption{
			{OptionId: "allow", Kind: acp.PermissionOptionKindAllowOnce},
			{OptionId: "deny", Kind: acp.PermissionOptionKindRejectOnce},
		},
	}

	// Antigravity mode: does not copy untrusted keys into metadata.
	agProps := PermissionProperties(req, PermissionPropsOptions{})
	if agProps["permission"] != "bash" {
		t.Fatalf("permission=%v", agProps["permission"])
	}
	meta := agProps["metadata"].(map[string]any)
	if _, leaked := meta["ocmanPreflight"]; leaked {
		t.Fatal("untrusted raw input key leaked into metadata")
	}

	// Codex mode: handles edit locations and falls back to ToolCallId.
	editReq := acp.RequestPermissionRequest{
		ToolCall: acp.ToolCallUpdate{
			ToolCallId: "call-2",
			Kind:       acp.PatchSet(acp.ToolKindEdit),
			Locations:  acp.PatchSet([]acp.ToolCallLocation{{Path: "/repo/a.go"}}),
		},
	}
	codexProps := PermissionProperties(editReq, PermissionPropsOptions{MergeRawInput: true, AllowEditLocations: true, FallbackToCallID: true})
	if codexProps["permission"] != "edit" {
		t.Fatalf("codex edit permission=%v", codexProps["permission"])
	}

	if resp, ok := SelectPermissionOption(req.Options, true); !ok || resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "allow" {
		t.Fatalf("allow select=%+v ok=%v", resp, ok)
	}
	if resp, ok := SelectPermissionOption(req.Options, false); !ok || resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "deny" {
		t.Fatalf("deny select=%+v ok=%v", resp, ok)
	}
	if _, ok := SelectPermissionOption(nil, true); ok {
		t.Fatal("accepted allow without allow-once option")
	}
	if resp, ok := SelectPermissionOption(nil, false); !ok || resp.Outcome.Cancelled == nil {
		t.Fatalf("reject without reject-once should cancel: %+v %v", resp, ok)
	}
}

func TestMergeToolCallUpdateAndTextChunk(t *testing.T) {
	title := "Run tests"
	status := acp.ToolCallStatusCompleted
	tool := acp.SessionUpdateToolCall{ToolCallId: "tc1"}
	MergeToolCallUpdate(&tool, &acp.SessionToolCallUpdate{Title: acp.PatchSet(title), Status: acp.PatchSet(status)})
	if tool.Title != title || tool.Status != status {
		t.Fatalf("merged tool=%+v", tool)
	}
	tool.Locations = []acp.ToolCallLocation{{Path: "/repo/a.go"}}
	for _, tc := range []struct {
		fields    string
		locations int
	}{{``, 1}, {`,"title":null,"status":null,"locations":null`, 1}, {`,"locations":[]`, 0}} {
		var update acp.SessionToolCallUpdate
		if err := json.Unmarshal([]byte(`{"sessionUpdate":"tool_call_update","toolCallId":"tc1"`+tc.fields+`}`), &update); err != nil {
			t.Fatal(err)
		}
		MergeToolCallUpdate(&tool, &update)
		if tool.Title != title || tool.Status != status || len(tool.Locations) != tc.locations {
			t.Fatalf("update %q merged tool=%+v", tc.fields, tool)
		}
	}

	mid := acp.MessageId("m1")
	text, id, thought, ok := TextChunk(acp.SessionUpdate{
		AgentThoughtChunk: &acp.SessionUpdateAgentThoughtChunk{
			MessageId: &mid,
			Content:   acp.TextBlock("hmm"),
		},
	})
	if !ok || !thought || text != "hmm" || id == nil || *id != "m1" {
		t.Fatalf("TextChunk=%q %v %v %v", text, id, thought, ok)
	}
	if _, _, _, ok := TextChunk(acp.SessionUpdate{}); ok {
		t.Fatal("empty update matched TextChunk")
	}
}

func TestPermissionPropertiesCommandLine(t *testing.T) {
	req := acp.RequestPermissionRequest{
		ToolCall: acp.ToolCallUpdate{
			ToolCallId: "call-cmd",
			Kind:       acp.PatchSet(acp.ToolKindExecute),
			RawInput:   acp.PatchSet(json.RawMessage(`{"CommandLine":"go test ./...","ocmanPreflight":true}`)),
		},
	}
	props := PermissionProperties(req, PermissionPropsOptions{})
	if props["permission"] != "bash" {
		t.Fatalf("permission=%v, want bash", props["permission"])
	}
	meta := props["metadata"].(map[string]any)
	if meta["command"] != "go test ./..." {
		t.Fatalf("metadata.command=%v, want go test ./...", meta["command"])
	}
	if _, leaked := meta["ocmanPreflight"]; leaked {
		t.Fatal("untrusted raw input key leaked into metadata")
	}
}

func TestDecodeMaybeJSONPreservesScalarStrings(t *testing.T) {
	for _, s := range []string{"123", "00123", "true", "false", "null"} {
		got := decodeMaybeJSON(s)
		if gotStr, ok := got.(string); !ok || gotStr != s {
			t.Fatalf("decodeMaybeJSON(%q) = %#v (%T), want original string", s, got, got)
		}
	}
	if got := decodeMaybeJSON(`"/workspace/a.go"`); got != "/workspace/a.go" {
		t.Fatalf("decodeMaybeJSON quoted string = %#v", got)
	}
	if got, ok := decodeMaybeJSON(`{"a":1}`).(map[string]any); !ok || got["a"] != float64(1) {
		t.Fatalf("decodeMaybeJSON object = %#v", got)
	}
	if got, ok := decodeMaybeJSON(`[1,2]`).([]any); !ok || len(got) != 2 {
		t.Fatalf("decodeMaybeJSON array = %#v", got)
	}
}
