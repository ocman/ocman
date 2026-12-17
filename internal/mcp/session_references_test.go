package mcp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/ocman/ocman/internal/mcpauth"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

func referenceRequest(args map[string]any, caller string) mcplib.CallToolRequest {
	req := mcplib.CallToolRequest{Header: http.Header{}}
	req.Params.Arguments = args
	if caller != "" {
		req.Header.Set(mcpauth.CallerPlatformHeader, "opencode")
		req.Header.Set(mcpauth.CallerSessionHeader, caller)
	}
	return req
}

func TestSessionReferenceMiddlewareStoresOnlyOcmanIDs(t *testing.T) {
	const own = "ocm_00000000-0000-4000-8000-000000000001"
	const other = "ocm_00000000-0000-4000-8000-000000000002"
	resolved := 0
	resolve := func(_ context.Context, kind, native string) (string, error) {
		resolved++
		if native == "ses_unknown" {
			return "", sessioncatalog.ErrNotFound
		}
		if native == "ses_broken" {
			return "", platforms.ErrHistoryUnavailable
		}
		if kind != "opencode" || native != "ses_caller" {
			return "", errors.New("unknown caller")
		}
		return own, nil
	}
	var seen map[string]any
	handler := SessionReferenceMiddleware(resolve)(func(_ context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
		seen = req.GetArguments()
		return mcplib.NewToolResultText("ok"), nil
	})
	call := func(args map[string]any, caller string) *mcplib.CallToolResult {
		t.Helper()
		seen = nil
		result, err := handler(t.Context(), referenceRequest(args, caller))
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	args := map[string]any{"session_id": "ses_caller", "parent_session_id": "ses_caller"}
	if call(args, "ses_caller").IsError || seen["session_id"] != own || seen["parent_session_id"] != own || resolved != 1 {
		t.Fatalf("caller's native ID was not replaced once: %+v resolved=%d", seen, resolved)
	}
	// platform means different things per tool; for create it picks the new
	// session's runtime. Rewriting the caller's ID must never set it.
	if _, set := seen["platform"]; set {
		t.Fatalf("caller platform injected: %+v", seen)
	}
	create := map[string]any{"action": "create", "session_id": "ses_caller", "model": "openai/gpt-5", "prompt": "x"}
	if call(create, "ses_caller").IsError || seen["session_id"] != own || seen["platform"] != nil {
		t.Fatalf("create destination platform changed: %+v", seen)
	}
	if args["session_id"] != "ses_caller" {
		t.Fatal("caller arguments were mutated")
	}
	if call(map[string]any{"session_id": "ses_caller", "platform": "opencode"}, "ses_caller").IsError || seen["platform"] != "opencode" {
		t.Fatalf("explicit platform was replaced: %+v", seen)
	}
	if call(map[string]any{"session_id": other}, "ses_caller").IsError || seen["session_id"] != other {
		t.Fatalf("Ocman ID changed: %+v", seen)
	}
	if call(map[string]any{"prompt": "x"}, "").IsError || seen["prompt"] != "x" {
		t.Fatal("unrelated call blocked")
	}
	for name, tc := range map[string]struct {
		args   map[string]any
		caller string
		want   string
	}{
		"no caller context":   {map[string]any{"session_id": "ses_caller"}, "", "must be an Ocman session ID"},
		"another native ID":   {map[string]any{"session_id": "ses_other"}, "ses_caller", "must be an Ocman session ID"},
		"native parent":       {map[string]any{"parent_session_id": "ses_other"}, "ses_caller", "parent_session_id must be"},
		"unresolvable caller": {map[string]any{"session_id": "ses_unknown"}, "ses_unknown", "no Ocman session ID yet; retry shortly"},
		"failed resolution":   {map[string]any{"session_id": "ses_broken"}, "ses_broken", "could not resolve the calling session"},
	} {
		result := call(tc.args, tc.caller)
		text := result.Content[0].(mcplib.TextContent).Text
		if !result.IsError || seen != nil || !strings.Contains(text, tc.want) {
			t.Errorf("%s: native reference reached the tool: %+v %+v", name, result, seen)
		}
		// Only a caller that is not catalogued yet is worth retrying.
		if name == "failed resolution" && strings.Contains(text, "retry") {
			t.Errorf("%s: permanent failure reported as transient: %s", name, text)
		}
	}
}
