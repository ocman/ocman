package codexprovider

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
	provider "github.com/ocman/ocman/internal/platforms/provider"
)

// codex-acp links an MCP approval to its call only by ID, or not at all when
// several calls wait on one server. Ocman's rules need the tool's name.
func TestACPMCPApprovalNamesTheTool(t *testing.T) {
	for _, tc := range []struct {
		scenario, permission, decision, input string
	}{
		{"linked", "mcp__ocman__plugin_session_tool", "once", "get_pull_request"},
		{"parallel", "mcp__ocman__plugin_session_tool", "once", ""},
		{"finished", "mcp__ocman__plugin_session_tool", "once", ""},
		{"other", "mcp__ocman__sessions", "reject", ""},
		{"mixed", "acp_tool", "reject", ""},
		{"unannounced", "acp_tool", "reject", ""},
		{"unmarked", "acp_tool", "reject", ""},
		{"wildcard", "acp_tool", "reject", ""},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			t.Setenv("FAKE_CODEX_ACP_MCP", tc.scenario)
			h, _ := acpHarness(t)
			createACP(t, h)
			sendACP(t, h, platforms.SendMessageRequest{Message: "hi"})
			request := platforms.LivePrompt(h.next("permission.asked", nil))
			if request["permission"] != tc.permission {
				t.Fatalf("permission = %v, want %s", request["permission"], tc.permission)
			}
			rules, err := provider.OpenRules("")
			if err != nil {
				t.Fatal(err)
			}
			if err := rules.SetForSession("thr", []platforms.PermissionRule{
				{Permission: "*", Pattern: "*", Action: "deny"},
				{Permission: "mcp__ocman__plugin_session_tool", Pattern: "*", Action: "allow"},
			}); err != nil {
				t.Fatal(err)
			}
			if got := rules.Decide(request); got != tc.decision {
				t.Errorf("decision = %q, want %q", got, tc.decision)
			}
			// The user and the reviewer see what the linked call would do.
			call := request["metadata"].(map[string]any)["acpToolCall"].(map[string]any)
			if tc.input != "" {
				args, _ := call["rawInput"].(map[string]any)["arguments"].(map[string]any)
				if args["tool"] != tc.input || !strings.Contains(call["title"].(string), "plugin_session_tool") {
					t.Errorf("shown call = %v", call)
				}
			}
			id := request["id"].(string)
			if code := h.call("POST", "/permissions/"+id+"/reply", platforms.RespondPermissionRequest{Reply: "once"}, nil); code != http.StatusNoContent {
				t.Fatal(code)
			}
			h.next("session.idle", nil)
		})
	}
}

// A waiting call whose name cannot be used still makes the request uncertain,
// in whichever order the calls are visited.
func TestMCPApprovalStaysUnnamedNextToAnUnusableName(t *testing.T) {
	turn := &acpTurn{items: map[string]*acpItem{}}
	for id, tool := range map[string]string{"m1": "plugin_session_tool", "m2": "plugin_*"} {
		turn.items[id] = &acpItem{tool: acp.SessionUpdateToolCall{ToolCallId: acp.ToolCallId(id),
			Meta:     acp.Meta{"is_mcp_tool_call": json.RawMessage("true")},
			RawInput: json.RawMessage(`{"server":"ocman","tool":"` + tool + `"}`)}}
	}
	a := &acpExecution{turns: map[string]*acpTurn{"thr": turn}}
	for range 64 { // map order varies between passes
		req := acp.RequestPermissionRequest{SessionId: "thr", Meta: acp.Meta{"is_mcp_tool_approval": json.RawMessage("true")},
			ToolCall: acp.ToolCallUpdate{ToolCallId: "standalone", RawInput: acp.PatchSet(json.RawMessage(`{"serverName":"ocman"}`))}}
		if name := a.nameMCPApproval(&req); name != "" {
			t.Fatalf("named %q", name)
		}
	}
}
