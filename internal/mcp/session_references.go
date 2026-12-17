package mcp

import (
	"context"
	"maps"
	"strings"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

// CallerResolver resolves the calling session, proven by MCP caller context,
// to its Ocman session ID and platform.
type CallerResolver func(ctx context.Context, kind, nativeID string) (id, platform string, err error)

var sessionReferenceArgs = []string{"session_id", "parent_session_id"}

// SessionReferenceMiddleware makes every tool receive Ocman session IDs. An
// agent knows only its own native ID, so a native reference is accepted only
// when it is the caller's, and is replaced by the caller's Ocman ID before
// any tool reads or stores it. Every other native reference is rejected.
func SessionReferenceMiddleware(resolve CallerResolver) mcpserver.ToolHandlerMiddleware {
	return func(next mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
		return func(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
			args, ok := req.Params.Arguments.(map[string]any)
			if !ok {
				return next(ctx, req)
			}
			var out map[string]any
			var caller *SessionCaller
			var callerID, callerPlatform string
			for _, key := range sessionReferenceArgs {
				value, ok := args[key].(string)
				if !ok || strings.TrimSpace(value) == "" || sessioncatalog.IsID(value) {
					continue
				}
				if caller == nil {
					var err error
					if caller, err = SessionCallerFromRequest(req); err != nil {
						return mcplib.NewToolResultError(err.Error()), nil
					}
				}
				if caller == nil || caller.SessionID != value {
					return mcplib.NewToolResultError(key + " must be an Ocman session ID (ocm_…); only the calling session may pass its own native ID"), nil
				}
				if callerID == "" {
					var err error
					callerID, callerPlatform, err = resolve(ctx, caller.Kind, caller.SessionID)
					if err != nil || !sessioncatalog.IsID(callerID) {
						return mcplib.NewToolResultError("the calling session has no Ocman session ID yet; retry shortly"), nil
					}
				}
				if out == nil {
					out = maps.Clone(args)
				}
				out[key] = callerID
				if platform, _ := args["platform"].(string); key == "session_id" && platform == "" && callerPlatform != "" {
					out["platform"] = callerPlatform
				}
			}
			if out != nil {
				req.Params.Arguments = out
			}
			return next(ctx, req)
		}
	}
}
