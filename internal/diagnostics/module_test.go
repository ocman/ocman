package diagnostics

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/module/moduletest"
)

func testDeps(path string) Deps {
	return Deps{
		Version: func() string { return "v9.8.7" },
		LogPath: func() string { return path },
		Started: time.Now().Add(-time.Hour),
		Checks: func(context.Context) []hostsvc.DoctorCheck {
			return []hostsvc.DoctorCheck{{Label: "tmux", OK: true, Detail: "/usr/bin/tmux"}, {Label: "Node.js", Detail: "not found"}}
		},
		Platforms: func() []string { return []string{"claudecode"} },
		Remotes: func(context.Context) ([]Remote, error) {
			return []Remote{{Enabled: true, Health: "offline", ProtocolVersion: 4}}, nil
		},
	}
}

func TestReportDownload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ocman.log")
	if err := os.WriteFile(path, []byte("level=warning msg=\"request failed\" request_id=abc123def456\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewModule(testDeps(path))
	if m.Name() != "diagnostics" {
		t.Fatal(m.Name())
	}
	rr := moduletest.Do(moduletest.Mount(m), http.MethodGet, "/api/diagnostics", "", "")
	if rr.Code != http.StatusOK || rr.Header().Get("Cache-Control") != "no-store" ||
		!strings.HasPrefix(rr.Header().Get("Content-Disposition"), `attachment; filename="ocman-diagnostics-`) {
		t.Fatalf("response = %d %v", rr.Code, rr.Header())
	}
	for _, want := range []string{
		"version: v9.8.7", "uptime: 1h0m0s", "tmux: ok /usr/bin/tmux", "Node.js: FAILED not found", "claudecode",
		"remote 1: enabled=true health=offline protocol=4", "request_id=abc123def456",
	} {
		if !strings.Contains(rr.Body.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, rr.Body.String())
		}
	}
}

func TestReportSaysWhatItCouldNotRead(t *testing.T) {
	d := testDeps(filepath.Join(t.TempDir(), "missing.log"))
	d.Remotes = func(context.Context) ([]Remote, error) { return nil, errors.New("database is closed") }
	got := NewModule(d).report(t.Context(), time.Now(), "")
	if !strings.Contains(got, "could not be read: database is closed") || strings.Count(got, "could not be read") != 2 {
		t.Fatalf("report = %s", got)
	}
	d.LogPath = func() string { return "" }
	if got := NewModule(d).report(t.Context(), time.Now(), ""); !strings.Contains(got, "logs to stderr only") {
		t.Fatalf("report = %s", got)
	}
}

func TestTailLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ocman.log")
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(limit int64, want string) {
		t.Helper()
		if got, err := tailLog(path, limit); err != nil || got != want {
			t.Errorf("tailLog(%d) = %q, %v, want %q", limit, got, err, want)
		}
	}
	write(path, "one\ntwo\nthree\n")
	check(100, "one\ntwo\nthree\n")
	check(10, "two\nthree\n") // cut exactly on a boundary
	check(8, "three\n")       // cut inside "two"
	write(path+".1", "older\nold\n")
	check(18, "old\none\ntwo\nthree\n")
	check(14, "one\ntwo\nthree\n")
}

func TestRedact(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ in, want string }{
		{"path=" + home + "/src/app", "path=~/src/app"},
		{"clone https://me:hunter2@git.example.com/r.git", "clone https://[redacted]@git.example.com/r.git"},
		{"GET https://api.example.com/x?key=abc failed", "GET https://api.example.com/x?[redacted] failed"},
		{"share https://relay.example.com/v/1#k=abc", "share https://relay.example.com/v/1?[redacted]"},
		{"Authorization: Bearer abcdefgh12345678", "Authorization: [redacted] [redacted]"},
		{`data="{\"password\":\"hunter2\",\"page\":\"/x\"}"`, `data="{\"password\":[redacted],\"page\":\"/x\"}"`},
		{"api_key=abc123, retry", "api_key=[redacted], retry"},
		{"using ghp_abcdefghijklmnopqrstuvwxyz01", "using [redacted]"},
		{"input_tokens=1234 session_id=ses_1 trace_id=4bf92f35", "input_tokens=1234 session_id=ses_1 trace_id=4bf92f35"},
	} {
		if got := redact(tc.in); got != tc.want {
			t.Errorf("redact(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
