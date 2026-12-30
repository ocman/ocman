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
		Platforms: func(context.Context) ([]Platform, error) {
			return []Platform{{ID: "claudecode", Kind: "claudecode", State: "available"}}, nil
		},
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
		"version: v9.8.7", "uptime: 1h0m0s", "tmux: ok /usr/bin/tmux", "Node.js: FAILED not found", "claudecode (claudecode): available",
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
	if !strings.Contains(got, "the text below can name them: database is closed") || strings.Count(got, "could not be read") != 2 {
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
		{"dial tcp 100.64.0.7:8230: lookup old-box.example on [fe80::1%en0]:53: refused", "dial tcp [address]: lookup [host] on [address]: refused"},
		{"dial tcp 127.0.0.1:4096, [::1]:4096 at 12:30:45", "dial tcp 127.0.0.1:4096, [::1]:4096 at 12:30:45"},
		{"input_tokens=1234 session_id=ses_1 trace_id=4bf92f35", "input_tokens=1234 session_id=ses_1 trace_id=4bf92f35"},
	} {
		if got := redact(tc.in); got != tc.want {
			t.Errorf("redact(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNameConnections(t *testing.T) {
	const local, remote, unknown = "cnx_11111111-2222-3333-4444-555555555555", "cnx_66666666-7777-8888-9999-aaaaaaaaaaaa", "cnx_bbbbbbbb-cccc-dddd-eeee-ffffffffffff"
	known := []Platform{{ID: local, Kind: "codex"}, {ID: "r-owner:" + remote, Kind: "opencode"}, {ID: "opencode", Kind: "opencode"}}
	for _, tc := range []struct{ in, want string }{
		{"directory=/x/" + local + "/runtime", "directory=/x/" + local + "(codex)/runtime"},
		{`data="{\"id\":\"` + local + `\"}"`, `data="{\"id\":\"` + local + `(codex)\"}"`},
		{`error="r-owner:` + remote + ` is gone"`, `error="r-owner:` + remote + `(opencode) is gone"`},
		{"platform=" + local + " platform_type=codex", "platform=" + local + " platform_type=codex"},
		{`platform="r-owner:` + remote + `" platform_type=opencode`, `platform="r-owner:` + remote + `" platform_type=opencode`},
		{"platform=" + unknown + " platform=opencode", "platform=" + unknown + " platform=opencode"},
	} {
		if got := nameConnections(tc.in, known); got != tc.want {
			t.Errorf("nameConnections(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRemoteMask(t *testing.T) {
	mask := remoteMask([]Remote{
		{Address: "grpcs://box.example.test:8230", Names: []string{"box", ""}},
		{Address: "192.0.2.9:8230", Names: []string{`Work "é"`, "BUILDER"}},
		{Address: "grpc://127.0.0.1:9000", Names: []string{"localhost", "\xff"}}, // an SSH tunnel
	})
	for _, tc := range []struct{ in, want string }{
		{"hello grpcs://box.example.test:8230: refused", "hello [remote 1]: refused"},
		{"valid for x, not box.example.test", "valid for x, not [remote 1]"},
		{"Box is not inbox or box_id", "[remote 1] is not inbox or box_id"},
		{`name="Work \"é\"" host=builder ip=192.0.2.9`, `name="[remote 2]" host=[remote 2] ip=[remote 2]`},
		{"dial 127.0.0.1:9000 localhost", "dial 127.0.0.1:9000 localhost"},
	} {
		if got := mask(tc.in); got != tc.want {
			t.Errorf("mask(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := remoteMask(nil)("box"); got != "box" {
		t.Errorf("no remotes: %q", got)
	}
}
