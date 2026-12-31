package acptest

import (
	"context"
	"encoding/json"

	acp "github.com/coder/acp-go-sdk"
)

// mcpApproval announces MCP calls and asks to run one, as codex-acp 2.5.0
// does. With one call waiting on a server the request carries only that call's
// ID; otherwise it names the server but neither the call nor the tool.
func (a *agent) mcpApproval(ctx context.Context, session acp.SessionId, scenario string) bool {
	start := func(id, tool string, meta map[string]any) {
		call := map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "kind": "execute", "status": "in_progress",
			"title":    "mcp.ocman." + tool,
			"rawInput": map[string]any{"server": "ocman", "tool": tool, "arguments": map[string]any{"tool": "get_pull_request"}}}
		if meta != nil {
			call["_meta"] = meta
		}
		a.notify(ctx, session, call)
	}
	mcp := map[string]any{"is_mcp_tool_call": true}
	linked := map[string]any{"toolCallId": "m1", "kind": "execute", "status": "pending"}
	unlinked := map[string]any{"toolCallId": "standalone", "kind": "execute", "status": "pending", "title": "MCP tool call approval",
		"rawInput": map[string]any{"serverName": "ocman", "description": "Allow the ocman MCP server to run a tool?"}}
	call := unlinked
	switch scenario {
	case "linked":
		start("m1", "plugin_session_tool", mcp)
		call = linked
	case "parallel":
		start("m1", "plugin_session_tool", mcp)
		start("m2", "plugin_session_tool", mcp)
	case "finished":
		start("m0", "sessions", mcp)
		a.notify(ctx, session, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "m0", "status": "completed"})
		start("m1", "plugin_session_tool", mcp)
		start("m2", "plugin_session_tool", mcp)
	case "other":
		start("m1", "sessions", mcp)
		call = linked
	case "mixed":
		start("m1", "plugin_session_tool", mcp)
		start("m2", "sessions", mcp)
	case "unannounced":
		call = linked
	case "unmarked": // a tool that is not an MCP call but whose input looks like one
		start("m1", "plugin_session_tool", nil)
		call = linked
	case "wildcard":
		start("m1", "*", mcp)
		call = linked
	}
	result, err := acp.SendRequest[acp.RequestPermissionResponse](a.conn, ctx, "session/request_permission", map[string]any{
		"sessionId": session, "toolCall": call, "_meta": map[string]any{"is_mcp_tool_approval": true},
		"options": []any{
			map[string]any{"optionId": "allow_once", "name": "Allow", "kind": "allow_once"},
			map[string]any{"optionId": "cancel", "name": "Cancel", "kind": "reject_once"},
		},
	})
	return err == nil && result.Outcome.Selected != nil && result.Outcome.Selected.OptionId == "allow_once"
}

func (a *agent) notify(ctx context.Context, session acp.SessionId, update map[string]any) {
	raw, _ := json.Marshal(map[string]any{"sessionId": session, "update": update})
	_ = a.conn.SendNotification(ctx, "session/update", json.RawMessage(raw))
}
