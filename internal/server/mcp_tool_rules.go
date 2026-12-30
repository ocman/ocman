package server

import (
	"context"
	"errors"
	"time"

	log "github.com/sirupsen/logrus"

	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/permissions"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

// mcpDeniedTools applies the calling session's permission rules to ocman's own
// tools. Not every platform asks ocman before an MCP call or names the tool
// when it does, and none of them hides a denied tool from the model.
func (s *Server) mcpDeniedTools(ctx context.Context, caller internalmcp.SessionCaller) (func(string) bool, error) {
	if p, ok := s.registry.Get(platforms.ID(caller.Kind)); ok && !ocmanOwnsRules(p) {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	row, err := s.sessions.LookupLocalCaller(ctx, caller.Kind, caller.SessionID)
	if errors.Is(err, sessioncatalog.ErrNotFound) || errors.Is(err, platforms.ErrNotFound) || errors.Is(err, platforms.ErrUnsupported) || errors.Is(err, sessioncatalog.ErrBindingConflict) {
		return nil, nil // no session, or no single one, to take rules from
	}
	var rules []platforms.PermissionRule
	var p platforms.Platform
	if err == nil {
		var ok bool
		if p, ok = s.registry.Get(platforms.ID(row.Platform)); !ok || !ocmanOwnsRules(p) {
			return nil, nil
		}
		rules, err = p.PermissionRules(ctx, row.ID)
	}
	if err != nil {
		if !errors.Is(err, sessioncatalog.ErrCreating) {
			log.WithContext(ctx).WithError(err).WithFields(log.Fields{"caller_platform": caller.Kind, "caller_session_id": caller.SessionID}).Warn("permission rules of an MCP caller could not be read")
		}
		return nil, err
	}
	if len(rules) == 0 {
		return nil, nil
	}
	set := permissions.RuleSet{Matcher: permissions.MatcherFor(p.Capabilities()), Configured: rules}
	return func(tool string) bool { return set.DeniesTool("mcp__ocman__"+tool, "ocman_"+tool) }, nil
}

// ocmanOwnsRules is false for OpenCode, which enforces a session's rules
// itself, and whose rules take a request to read.
func ocmanOwnsRules(p platforms.Platform) bool {
	caps := p.Capabilities()
	return caps.PermissionRules && caps.ExactPatterns
}
