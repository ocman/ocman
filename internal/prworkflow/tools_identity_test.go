package prworkflow

import (
	"testing"

	mcplib "github.com/mark3labs/mcp-go/mcp"
)

func TestPRToolMalformedIdentityStillRejected(t *testing.T) {
	for _, id := range []string{"a/b", "%2e%2e", "..", " s1", "s?platform=other"} {
		result := handlePRTool(t.Context(), nil, toolRequest(map[string]any{"action": "link", "session_id": id, "platform": "opencode"}))
		if !result.IsError || result.Content[0].(mcplib.TextContent).Text != "session_id must be a nonempty path segment" {
			t.Fatalf("malformed identity %q: %+v", id, result)
		}
	}
}
