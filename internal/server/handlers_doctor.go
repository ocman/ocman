package server

import (
	"context"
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
	httpx.WriteJSON(w, map[string]any{"checks": s.doctorChecks(r.Context()), "logPath": s.logPath})
}

func (s *Server) doctorChecks(ctx context.Context) []hostsvc.DoctorCheck {
	var checks []hostsvc.DoctorCheck
	if c, ok := s.openCodeVersionCheck(); ok {
		checks = append(checks, c)
	}
	checks = append(checks, s.router().Local().Doctor(ctx)...)
	return append(checks, s.mcpListenerCheck(), s.loginShellPathCheck())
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
