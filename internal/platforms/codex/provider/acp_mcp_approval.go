package codexprovider

import (
	"encoding/json"
	"strings"

	acp "github.com/coder/acp-go-sdk"
)

// mcpCall is the input codex-acp reports for an announced MCP tool call.
type mcpCall struct {
	Server string `json:"server"`
	Tool   string `json:"tool"`
}

// nameMCPApproval returns the permission an MCP tool approval asks for,
// mcp__server__tool as for Claude, and shows the call in req. codex-acp never
// names the tool in the request: it sends the ID of the announced call, or only
// the server when several calls wait there. It returns "" when the tool is not
// certain, so no rule for a tool can answer the request.
//
// The announcements are complete when a request arrives: codex-acp sends its
// queued updates before it asks, and the SDK runs a request only after the
// updates before it (see acpexec.Handlers).
func (a *acpExecution) nameMCPApproval(req *acp.RequestPermissionRequest) string {
	if !metaFlag(req.Meta, "is_mcp_tool_approval") {
		return ""
	}
	a.mu.Lock()
	turn := a.turns[string(req.SessionId)]
	a.mu.Unlock()
	if turn == nil {
		return ""
	}
	turn.mu.Lock()
	defer turn.mu.Unlock()
	if entry := turn.items[string(req.ToolCall.ToolCallId)]; entry != nil {
		call, ok := announcedMCPCall(entry.tool)
		if !ok {
			return ""
		}
		req.ToolCall.Title = acp.PatchSet(entry.tool.Title)
		req.ToolCall.RawInput = acp.PatchSet(entry.tool.RawInput)
		return call.permission()
	}
	raw, _ := req.ToolCall.RawInput.Value()
	var input struct {
		ServerName string `json:"serverName"`
	}
	if json.Unmarshal(raw, &input) != nil || input.ServerName == "" {
		return ""
	}
	// Any call still open on that server may be the one that asks.
	name := ""
	for _, entry := range turn.items {
		call, ok := announcedMCPCall(entry.tool)
		if !ok || call.Server != input.ServerName || entry.tool.Status == acp.ToolCallStatusCompleted || entry.tool.Status == acp.ToolCallStatusFailed {
			continue
		}
		permission := call.permission()
		if permission == "" || (name != "" && name != permission) {
			return ""
		}
		name = permission
	}
	return name
}

func announcedMCPCall(tool acp.SessionUpdateToolCall) (mcpCall, bool) {
	var call mcpCall
	if !metaFlag(tool.Meta, "is_mcp_tool_call") || json.Unmarshal(tool.RawInput, &call) != nil {
		return mcpCall{}, false
	}
	return call, call.Server != "" && call.Tool != ""
}

// permission is empty for a name that "Allow always" would store as a glob.
func (c mcpCall) permission() string {
	name := "mcp__" + c.Server + "__" + c.Tool
	if strings.ContainsAny(name, `*?\`) {
		return ""
	}
	return name
}

func metaFlag(meta acp.Meta, key string) bool {
	var set bool
	return meta.Get(key, &set) == nil && set
}
