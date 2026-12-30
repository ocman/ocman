package mcp

import (
	"context"
	"errors"
	"net/http"
	"testing"

	mcplib "github.com/mark3labs/mcp-go/mcp"

	"github.com/ocman/ocman/internal/mcpauth"
)

func TestToolDenierUsesPerCallAndHeaderIdentity(t *testing.T) {
	deny := ToolDenier(func(_ context.Context, caller SessionCaller) (func(string) bool, error) {
		if caller.SessionID == "broken" {
			return nil, errors.New("unknown rules")
		}
		return func(tool string) bool {
			return caller == SessionCaller{Kind: "opencode", SessionID: "ses"} && tool == "inbox"
		}, nil
	})
	handler := deny.middleware(func(context.Context, mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
		return mcplib.NewToolResultText("ok"), nil
	})
	for _, tc := range []struct {
		tool, meta, kind string
		refused          bool
	}{{"inbox", "ses", "", true}, {"notes", "ses", "", false}, {"inbox", "broken", "", true}, {"inbox", "", "", false}, {"inbox", "", "codex", true}} {
		req := mcplib.CallToolRequest{Header: http.Header{}}
		req.Params.Name = tc.tool
		if tc.meta != "" {
			req.Params.Meta = &mcplib.Meta{AdditionalFields: map[string]any{"ai.opencode/sessionID": tc.meta}}
		}
		req.Header.Set(mcpauth.CallerPlatformHeader, tc.kind) // without a session: invalid
		if result, err := handler(t.Context(), req); err != nil || result.IsError != tc.refused {
			t.Errorf("%+v: %+v %v", tc, result, err)
		}
	}

	for session, want := range map[string]int{"ses": 1, "broken": 2, "": 2} {
		req := &mcplib.ListToolsRequest{Header: http.Header{}}
		if session != "" {
			req.Header.Set(mcpauth.CallerPlatformHeader, "opencode")
			req.Header.Set(mcpauth.CallerSessionHeader, session)
		}
		result := &mcplib.ListToolsResult{Tools: []mcplib.Tool{{Name: "inbox"}, {Name: "notes"}}}
		if deny.hideDenied(t.Context(), nil, req, result); len(result.Tools) != want {
			t.Errorf("%q sees %+v", session, result.Tools)
		}
	}
}
