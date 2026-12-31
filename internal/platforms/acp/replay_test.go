package acpexec

import (
	"encoding/json"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

// The first two results and the null content are shapes recorded from Grok 2.0.31.
func TestToolCallOutput(t *testing.T) {
	const emptyText = `[{"type":"content","content":{"type":"text","text":""}}]`
	for _, tc := range []struct{ name, content, rawOutput, want string }{
		{"command without output", emptyText, `{"type":"Bash","output":[],"output_for_prompt":"","exit_code":0,"command":"cp a b","truncated":false,"signal":null,"timed_out":false}`, ""},
		{"image", `[{"type":"content","content":{"type":"image","data":"aGk=","mimeType":"image/png"}}]`, `{"type":"ReadFile","ImageContent":{"data":"aGk="}}`, ""},
		{"empty text and a raw array", emptyText, `["a"]`, ""},
		{"empty text and a raw string", emptyText, `"raw"`, "raw"},
		{"text wins over raw output", `[{"type":"content","content":{"type":"text","text":"hi"}}]`, `{"a":1}`, "hi"},
		{"null content", `null`, `{"a":1}`, `{"a":1}`},
		{"no content blocks", `[]`, `["a"]`, `["a"]`},
		{"terminal only", `[{"type":"terminal","terminalId":"t1"}]`, `{"a":1}`, `{"a":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var call acp.SessionUpdateToolCall
			if err := json.Unmarshal([]byte(`{"toolCallId":"c1","title":"Tool","status":"completed","content":`+tc.content+`,"rawOutput":`+tc.rawOutput+`}`), &call); err != nil {
				t.Fatal(err)
			}
			state := ToolCallPart(call, "c1", 1)["state"].(map[string]any)
			if state["output"] != tc.want {
				t.Fatalf("output = %q, want %q", state["output"], tc.want)
			}
		})
	}
}
