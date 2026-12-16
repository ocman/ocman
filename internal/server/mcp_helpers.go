package server

import (
	"context"
	"errors"
	"fmt"
	"github.com/ocman/ocman/internal/db"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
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

// Catalogue identities name the native kind; MCP responses and subsequent
// operations must retain the exact account registration key.
func (s sessionMCPService) identityPlatform(ctx context.Context, info *platforms.SessionIdentity) string {
	if _, key, ok := s.server.registry.PlatformForCanonicalSource(ctx, info.OwnerID, info.Platform, info.SourceKey); ok {
		return string(key)
	}
	return info.Platform
}

func (s sessionMCPService) enrichDetail(ctx context.Context, adapter platforms.Platform, id string, detail *platforms.SessionDetail) {
	key := string(adapter.ID())
	if registered, ok := s.server.registry.KeyFor(adapter); ok {
		key = string(registered)
	}
	s.server.enrichSessionDetail(ctx, string(adapter.ID()), id, detail, !isRemotePlatformID(key))
	s.server.enrichTurnFailureHistory(ctx, key, id, detail)
	s.server.enrichSessionCreator(ctx, key, id, detail)
	detail.Session.Platform = key
	for i := range detail.SessionTree {
		detail.SessionTree[i].Platform = key
	}
}

// applyCatalogueOrigins fills the creation origin that platform summaries omit,
// so MCP callers can select or exclude routine and plugin sessions. It reads
// one indexed batch from the session catalogue and leaves unknown rows as-is.
func (s *Server) applyCatalogueOrigins(ctx context.Context, sessions []db.Session) error {
	if s.stateDB == nil {
		return nil
	}
	var ids []string
	for _, session := range sessions {
		if session.Origin == "" && sessioncatalog.IsID(session.ID) {
			ids = append(ids, session.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	catalogue, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		return err
	}
	rows, err := catalogue.GetMany(ctx, ids)
	if err != nil {
		return err
	}
	for i := range sessions {
		if row, ok := rows[sessions[i].ID]; ok && sessions[i].Origin == "" {
			sessions[i].Origin, sessions[i].OriginID = string(row.Origin), row.OriginID
		}
	}
	return nil
}

func (s *Server) checkPluginToolRuntime(ctx context.Context, platformID, endpoint, directory string) error {
	adapter, ok := s.registry.Get(platforms.ID(platformID))
	if !ok {
		return platforms.ErrPlatformUnreachable
	}
	if adapter.ID().Base() != platforms.OpenCodeID {
		return nil // other runtimes receive their MCP configuration from Ocman
	}
	probe, ok := adapter.(interface {
		CheckToolRuntime(context.Context, string, string, string, bool) error
	})
	if !ok {
		return platforms.ErrUnsupported
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.pluginMCPReady:
	}
	if p := s.sessionPreparation; p != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.readyCh:
		}
	}
	if reason := s.mcpUnavailableReason(); reason != "" {
		return errors.New(reason)
	}
	return probe.CheckToolRuntime(ctx, endpoint, directory, s.mcpServerURL(), s.mcpAddr != "")
}

// projectDirectory resolves only ingested owner-local project metadata. Missing
// or ambiguous evidence never falls back to the native platform database.
func (s *Server) projectDirectory() func(context.Context, string) (string, error) {
	if s.historyAnalytics == nil || s.historyAnalytics.Store == nil {
		return nil
	}
	return func(ctx context.Context, id string) (string, error) {
		return s.historyAnalytics.Store.ProjectDirectory(ctx, s.historyOwner, id)
	}
}

// liveCatalog is the directory catalog of the first available local
// adapter answering live, or nil when no instance answers live (the historical
// LiveConnection=false fallback is not a live catalog).
func (s *Server) liveCatalog(ctx context.Context, directory string) *platforms.DirectoryCatalog {
	if s.registry == nil {
		return nil
	}
	for _, p := range s.registry.Platforms() {
		if !isLocalAdapter(p) || !p.Available(ctx) {
			continue
		}
		catalog, err := p.DirectoryCatalog(ctx, platforms.DirectoryCatalogRequest{Directory: directory})
		if err != nil || catalog == nil || !catalog.LiveConnection {
			continue
		}
		return catalog
	}
	return nil
}
