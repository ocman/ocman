package prworkflow

import (
	"strings"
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

// An Ocman session ID needs no platform. A native ID does, and so does a call
// that also scopes the owner, which only the directory lookup can check.
func TestPRToolPlatformIsOptionalForOcmanSessionIDs(t *testing.T) {
	const id = "ocm_00000000-0000-4000-8000-000000000001"
	x := ownerFixture(t)
	call := func(args map[string]any) *mcplib.CallToolResult {
		t.Helper()
		result, err := x.m.Tools()[0].Handler(t.Context(), toolRequest(args))
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	link := map[string]any{"action": "link", "session_id": id, "host": "github.com", "repo": "team/repo", "number": float64(42)}
	if result := call(link); result.IsError {
		t.Fatalf("link by session ID: %+v", result.Content)
	}
	if links, err := x.m.links(t.Context(), id); err != nil || len(links) != 1 {
		t.Fatalf("links = %+v, %v", links, err)
	}
	for _, args := range []map[string]any{
		{"action": "linked", "session_id": id},
		{"action": "checks", "session_id": id, "host": "github.com", "repo": "team/repo", "number": float64(42)},
	} {
		if result := call(args); result.IsError {
			t.Errorf("%s by session ID: %+v", args["action"], result.Content)
		}
	}
	for _, args := range []map[string]any{
		{"action": "linked", "session_id": "ses_native"},
		{"action": "linked", "session_id": id, "remote_id": "box"},
	} {
		if result := call(args); !result.IsError || !strings.Contains(result.Content[0].(mcplib.TextContent).Text, "missing required fields") {
			t.Errorf("%v accepted: %+v", args, result.Content)
		}
	}
}
