package mcp

import (
	"context"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

// ToolDenier returns which tools the calling session's permission rules deny,
// or nil when none are. An error means that its rules are not known.
type ToolDenier func(ctx context.Context, caller SessionCaller) (func(tool string) bool, error)

// middleware refuses denied tools. Unknown rules must never widen access, so
// the call is also refused when they cannot be read.
func (deny ToolDenier) middleware(next mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
		caller, err := SessionCallerFromRequest(req)
		if err != nil {
			return mcplib.NewToolResultError(err.Error()), nil
		}
		if caller == nil {
			return next(ctx, req)
		}
		denied, err := deny(ctx, *caller)
		if err != nil {
			return mcplib.NewToolResultError("the calling session's permission rules could not be read, so nothing was done; retry shortly"), nil
		}
		if denied != nil && denied(req.Params.Name) {
			return mcplib.NewToolResultError("this session's permission rules deny the " + req.Params.Name + " tool; do not retry or work around it"), nil
		}
		return next(ctx, req)
	}
}

// hideDenied leaves denied tools out of the list for clients that name their
// session when listing. It is a courtesy: only the middleware enforces.
func (deny ToolDenier) hideDenied(ctx context.Context, _ any, req *mcplib.ListToolsRequest, result *mcplib.ListToolsResult) {
	caller, err := sessionCallerFromHeader(req.Header)
	if err != nil || caller == nil {
		return
	}
	denied, err := deny(ctx, *caller)
	if err != nil || denied == nil {
		return
	}
	kept := make([]mcplib.Tool, 0, len(result.Tools))
	for _, tool := range result.Tools {
		if !denied(tool.Name) {
			kept = append(kept, tool)
		}
	}
	result.Tools = kept
}
