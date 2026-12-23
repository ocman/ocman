package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
)

type doctorHost struct {
	hostsvc.Host
	checks []hostsvc.DoctorCheck
}

func (h doctorHost) Doctor(context.Context) []hostsvc.DoctorCheck { return h.checks }

func TestHandleDoctorMixedResults(t *testing.T) {
	srv := testServer(t)
	srv.hostRouter = hostsvc.NewRouter(doctorHost{checks: []hostsvc.DoctorCheck{
		{ID: "opencode", Required: true, OK: true, Detail: "/usr/bin/opencode"},
		{ID: "tmux", OK: false, Detail: "tmux not found on PATH", Hint: "brew install tmux"},
	}})
	srv.WithStartupIssues(StartupIssue{ID: "opencode-db-missing", Message: "OpenCode database not found at /x"}).
		WithToolPathError(errors.New("boom")).
		WithLogPath("/tmp/ocman.log")
	srv.mcpListenErr = "127.0.0.1:8227: address already in use"

	rr := httptest.NewRecorder()
	srv.handleDoctor(rr, httptest.NewRequest(http.MethodGet, "/api/doctor", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
	}
	var got struct {
		Checks  []hostsvc.DoctorCheck `json:"checks"`
		LogPath string                `json:"logPath"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.LogPath != "/tmp/ocman.log" {
		t.Errorf("logPath = %q", got.LogPath)
	}
	want := []struct {
		id string
		ok bool
	}{{"opencode-db", false}, {"opencode", true}, {"tmux", false}, {"mcp-listener", false}, {"login-shell-path", false}}
	if len(got.Checks) != len(want) {
		t.Fatalf("checks = %+v", got.Checks)
	}
	for i, w := range want {
		c := got.Checks[i]
		if c.ID != w.id || c.OK != w.ok {
			t.Errorf("check %d = %+v, want id=%s ok=%v", i, c, w.id, w.ok)
		}
		if !c.OK && c.ID != "tmux" && c.Hint == "" {
			t.Errorf("failing check %s has no hint", c.ID)
		}
	}
	if got.Checks[0].Required {
		t.Error("opencode-db must not block the dashboard")
	}
}

func TestDoctorMissingOnlyOpenCodeDatabaseIsOptional(t *testing.T) {
	srv, _ := newSessionsTestServer(t)
	srv.WithStartupIssues(StartupIssue{ID: IssueOpenCodeDBMissing, Message: "OpenCode database not found at /isolated/opencode.db"})
	srv.hostRouter = hostsvc.NewRouter(doctorHost{})
	rr := httptest.NewRecorder()
	srv.handleDoctor(rr, httptest.NewRequest(http.MethodGet, "/api/doctor", nil))
	var got struct {
		Checks []hostsvc.DoctorCheck `json:"checks"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Checks) == 0 || got.Checks[0].ID != "opencode-db" || got.Checks[0].OK || got.Checks[0].Required {
		t.Fatalf("missing OpenCode must be reported without blocking: %+v", got.Checks)
	}
}

func TestDoctorChecksHealthy(t *testing.T) {
	srv := testServer(t)
	srv.mcpAddr = "127.0.0.1:8227"
	if c := srv.mcpListenerCheck(); !c.OK {
		t.Errorf("mcp-listener = %+v", c)
	}
	srv.mcpAddr = ""
	if c := srv.mcpListenerCheck(); c.OK || c.Detail == "" {
		t.Errorf("disabled mcp-listener = %+v", c)
	}
	if c := srv.loginShellPathCheck(); !c.OK {
		t.Errorf("login-shell-path = %+v", c)
	}
	srv.db = nil
	if c := srv.openCodeDBCheck(); c.OK {
		t.Errorf("opencode-db without db = %+v", c)
	}
}

// A Claude-only ocman lists no OpenCode database check, so the setup
// panel never blocks on it (FR-1).
func TestDoctorWithoutOpenCodeSkipsItsDatabase(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	reg.Register(&fakePlatform{PlatformID: "claudecode"})
	srv.hostRouter = hostsvc.NewRouter(doctorHost{})
	rr := httptest.NewRecorder()
	srv.handleDoctor(rr, httptest.NewRequest(http.MethodGet, "/api/doctor", nil))
	var got struct {
		Checks []hostsvc.DoctorCheck `json:"checks"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, c := range got.Checks {
		if c.ID == "opencode-db" || (c.Required && !c.OK) {
			t.Fatalf("blocking check without OpenCode: %+v", c)
		}
	}
}

// An OpenCode older than v2 disabled the platform at startup: the doctor
// says why and blocks setup only when nothing else can run.
func TestDoctorReportsUnsupportedOpenCodeVersion(t *testing.T) {
	for _, tt := range []struct {
		name     string
		other    bool
		required bool
	}{{"only OpenCode", false, true}, {"with Claude", true, false}} {
		t.Run(tt.name, func(t *testing.T) {
			srv, reg := newSessionsTestServer(t)
			if tt.other {
				reg.Register(&fakePlatform{PlatformID: "claudecode"})
			}
			srv.WithStartupIssues(StartupIssue{ID: IssueOpenCodeUnsupported, Message: "OpenCode v1 is installed", Hint: "Upgrade"})
			srv.hostRouter = hostsvc.NewRouter(doctorHost{})
			rr := httptest.NewRecorder()
			srv.handleDoctor(rr, httptest.NewRequest(http.MethodGet, "/api/doctor", nil))
			var got struct {
				Checks []hostsvc.DoctorCheck `json:"checks"`
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if len(got.Checks) == 0 {
				t.Fatal("no checks")
			}
			c := got.Checks[0]
			if c.ID != "opencode-version" || c.OK || c.Required != tt.required || c.Detail != "OpenCode v1 is installed" || c.Hint != "Upgrade" {
				t.Fatalf("version check = %+v", c)
			}
			for _, c := range got.Checks {
				if c.ID == "opencode-db" {
					t.Fatalf("database check shown for a refused OpenCode: %+v", c)
				}
			}
		})
	}
}

// An explicitly selected Antigravity that failed to build is reported, not
// silently omitted, and blocks setup only when nothing else can run.
func TestDoctorReportsUnavailableAntigravity(t *testing.T) {
	for _, tt := range []struct {
		name     string
		other    bool
		required bool
	}{{"only Antigravity", false, true}, {"with Claude", true, false}} {
		t.Run(tt.name, func(t *testing.T) {
			srv, reg := newSessionsTestServer(t)
			if tt.other {
				reg.Register(&fakePlatform{PlatformID: "claudecode"})
			}
			srv.WithStartupIssues(StartupIssue{ID: IssueAntigravityUnavailable, Message: "Antigravity could not start: boom", Hint: "Check"})
			srv.hostRouter = hostsvc.NewRouter(doctorHost{})
			rr := httptest.NewRecorder()
			srv.handleDoctor(rr, httptest.NewRequest(http.MethodGet, "/api/doctor", nil))
			var got struct {
				Checks []hostsvc.DoctorCheck `json:"checks"`
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			for _, c := range got.Checks {
				if c.ID == IssueAntigravityUnavailable {
					if c.OK || c.Required != tt.required || c.Detail != "Antigravity could not start: boom" || c.Hint != "Check" {
						t.Fatalf("Antigravity check = %+v", c)
					}
					return
				}
			}
			t.Fatalf("no Antigravity check in %+v", got.Checks)
		})
	}
}
