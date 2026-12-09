package server

import (
	"net/http"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
)

// WithToolPathError records the toolpath.Ensure result so the doctor can
// report a login-shell PATH that could not be read.
func (s *Server) WithToolPathError(err error) *Server {
	s.toolPathErr = err
	return s
}

// handleDoctor reports structured prerequisite checks so the UI can
// explain what is missing and how to fix it. Host-scoped checks come
// from the local Host; process-scoped ones are added around them.
func (s *Server) handleDoctor(w http.ResponseWriter, r *http.Request) {
	var checks []hostsvc.DoctorCheck
	if c, ok := s.openCodeVersionCheck(); ok {
		checks = append(checks, c)
	} else if db := s.openCodeDBCheck(); s.connections == nil && (s.openCodeEnabled() || db.Hint != "") {
		// OpenCode's database is a prerequisite only when OpenCode was asked
		// for: a Claude-only ocman must not be blocked on it (FR-1).
		// Named connections own their databases; s.db is only the legacy handle.
		checks = append(checks, db)
	}
	checks = append(checks, s.router().Local().Doctor(r.Context())...)
	if issue, ok := s.startupIssue(IssueAntigravityUnavailable); ok {
		checks = append(checks, hostsvc.DoctorCheck{ID: issue.ID, Label: "Antigravity", Required: len(s.registry.Platforms()) == 0, Detail: issue.Message, Hint: issue.Hint})
	}
	checks = append(checks, s.mcpListenerCheck(), s.loginShellPathCheck())
	httpx.WriteJSON(w, map[string]any{"checks": checks, "logPath": s.logPath})
}

func (s *Server) openCodeDBCheck() hostsvc.DoctorCheck {
	// A registered platform lets the app run even when OpenCode was skipped.
	c := hostsvc.DoctorCheck{ID: "opencode-db", Label: "OpenCode database", Required: s.openCodeEnabled() || len(s.registry.Platforms()) == 0}
	if issue, ok := s.startupIssue(IssueOpenCodeDBMissing); ok {
		c.Detail, c.Hint = issue.Message, "Run OpenCode once so it creates its database, then restart ocman"
		return c
	}
	if s.db == nil {
		c.Detail = "OpenCode platform is disabled (-platforms)"
		return c
	}
	c.OK, c.Detail = true, "opened"
	return c
}

// openCodeVersionCheck reports an installed OpenCode older than v2, which
// disabled the OpenCode platform at startup. It blocks setup only when no
// other platform is available.
func (s *Server) openCodeVersionCheck() (hostsvc.DoctorCheck, bool) {
	issue, ok := s.startupIssue(IssueOpenCodeUnsupported)
	if !ok {
		return hostsvc.DoctorCheck{}, false
	}
	return hostsvc.DoctorCheck{
		ID: "opencode-version", Label: "OpenCode version", Required: len(s.registry.Platforms()) == 0,
		Detail: issue.Message, Hint: issue.Hint,
	}, true
}

func (s *Server) mcpListenerCheck() hostsvc.DoctorCheck {
	c := hostsvc.DoctorCheck{ID: "mcp-listener", Label: "MCP listener"}
	switch {
	case s.mcpListenErr != "":
		c.Detail, c.Hint = s.mcpListenErr, "Free the -mcp-addr port or pick another loopback address, then restart ocman"
	case s.mcpAddr == "":
		c.Detail = "dedicated listener disabled; /mcp is served on the main port"
	default:
		c.OK, c.Detail = true, s.mcpServerURL()
	}
	return c
}

func (s *Server) loginShellPathCheck() hostsvc.DoctorCheck {
	c := hostsvc.DoctorCheck{ID: "login-shell-path", Label: "Login shell PATH", OK: s.toolPathErr == nil}
	if s.toolPathErr != nil {
		c.Detail = s.toolPathErr.Error()
		c.Hint = "Launched from Finder? Your login shell PATH could not be read; install tools in /usr/local/bin or /opt/homebrew/bin"
	}
	return c
}
