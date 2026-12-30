package mcp

import (
	"fmt"
	"net/http"
	"strings"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/ocman/ocman/internal/mcpauth"
)

// SessionCaller is transport correlation, not authentication or execution
// authority. The service must prove its owner/source in the session catalogue.
type SessionCaller struct {
	Kind      string
	SessionID string
}

// SessionCallerFromRequest extracts correlation for catalogue validation by the caller.
func SessionCallerFromRequest(req mcplib.CallToolRequest) (*SessionCaller, error) {
	caller, err := sessionCallerFromHeader(req.Header)
	if err != nil {
		return nil, err
	}
	if req.Params.Meta != nil {
		if value, present := req.Params.Meta.AdditionalFields["ai.opencode/sessionID"]; present {
			id, ok := value.(string)
			if !ok || id == "" || strings.TrimSpace(id) != id {
				return nil, fmt.Errorf("invalid OpenCode caller metadata")
			}
			native := SessionCaller{Kind: "opencode", SessionID: id}
			if caller != nil && *caller != native {
				return nil, fmt.Errorf("conflicting MCP caller context")
			}
			caller = &native
		}
	}
	return caller, nil
}

// sessionCallerFromHeader returns nil when the client does not name a session.
func sessionCallerFromHeader(header http.Header) (*SessionCaller, error) {
	kind, id := header.Get(mcpauth.CallerPlatformHeader), header.Get(mcpauth.CallerSessionHeader)
	if kind == "" && id == "" {
		return nil, nil
	}
	if strings.TrimSpace(kind) != kind || strings.TrimSpace(id) != id || kind == "" || id == "" {
		return nil, fmt.Errorf("invalid MCP caller headers")
	}
	return &SessionCaller{Kind: kind, SessionID: id}, nil
}
