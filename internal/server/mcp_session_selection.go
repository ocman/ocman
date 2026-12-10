package server

import (
	"context"
	"fmt"

	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
)

func mcpSelectionError(format string, args ...any) error {
	return fmt.Errorf("%w: %s; ask the user to clarify the requested platform/model; do not omit it or substitute defaults", internalmcp.ErrInvalidSessionCreate, fmt.Sprintf(format, args...))
}

// Explicit models must resolve on the destination before any runtime or worktree
// is launched. Admission of an asynchronous prompt is not proof it can execute.
func (s sessionMCPService) validateCreateModel(ctx context.Context, platformID, directory, ref string) error {
	available, err := s.server.sessions.ModelAvailable(ctx, platformID, platforms.DirectoryCatalogRequest{Directory: directory}, ref)
	if err != nil {
		return mcpSelectionError("cannot verify model %q on platform %q", ref, platformID)
	}
	if !available {
		return mcpSelectionError("model %q is not available on platform %q", ref, platformID)
	}
	return nil
}
