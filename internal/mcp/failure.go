package mcp

import (
	"context"
	"net/http"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/httpx"
)

// RequestFailed logs why a tool call failed and answers only the generic
// message, because the cause may name private state. The fields identify what
// the call was about; empty ones are left out. Never pass prompts or content.
func RequestFailed(ctx context.Context, tool, action, message string, err error, fields log.Fields) *mcplib.CallToolResult {
	if ctx.Err() == nil { // a caller that went away is not a failure
		entry := log.WithContext(ctx).WithError(err).WithFields(log.Fields{"tool": tool, "action": action})
		for key, value := range fields {
			if value != "" {
				entry = entry.WithField(key, value)
			}
		}
		entry.Warn("MCP tool request failed")
	}
	return mcplib.NewToolResultError(message)
}

func sessionRequestFailed(ctx context.Context, action, platform, id string, err error) *mcplib.CallToolResult {
	return RequestFailed(ctx, "sessions", action, "session request failed", err, log.Fields{"platform": platform, "session_id": id})
}

// WithToolLog gives a handler that serves a tool call the log fields that name
// the call. An HTTP request gets them from the server's middleware.
func WithToolLog(ctx context.Context, w http.ResponseWriter, tool, action string) http.ResponseWriter {
	w = httpx.WithRequestLog(ctx, w)
	httpx.AddLogFields(w, log.Fields{"tool": tool, "action": action})
	return w
}
