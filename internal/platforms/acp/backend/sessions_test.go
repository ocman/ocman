package acpbackend

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestRuntimeInventoryAndControlRequests(t *testing.T) {
	opts := testOptions(t) // Missing CLI: none of these requests may launch it.
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	s := &session{id: fakeID, dir: opts.Dir, created: 123, status: db.StatusDone}
	b.sessions[fakeID] = s
	b.sessions[foreignID] = &session{id: foreignID, dir: filepath.Join(opts.Dir, "another"), created: 234, status: db.StatusInterrupted}

	for _, query := range []string{"runtime=1", "live=1"} {
		var rows []db.Session
		call(t, b, http.MethodGet, "/sessions?"+query, "", 200, &rows)
		if len(rows) != 2 {
			t.Fatalf("%s: inventory = %+v", query, rows)
		}
		call(t, b, http.MethodGet, "/sessions?"+query+"&directory="+url.QueryEscape(opts.Dir), "", 200, &rows)
		if len(rows) != 1 || rows[0].ID != fakeID || rows[0].Directory != opts.Dir || rows[0].Status != db.StatusDone ||
			rows[0].Platform != platformID || rows[0].TimeCreated != 123 || rows[0].TimeUpdated != 123 {
			t.Fatalf("%s: filtered inventory = %+v", query, rows)
		}
		call(t, b, http.MethodGet, "/sessions?"+query+"&directory="+url.QueryEscape(filepath.Dir(opts.Dir)), "", 200, &rows)
		if rows == nil || len(rows) != 0 {
			t.Fatalf("%s: unmatched inventory = %+v", query, rows)
		}
	}

	path := "/sessions/" + fakeID
	for _, tc := range []struct {
		name, method, path, body string
		status                   int
	}{
		{"no transcript browsing", http.MethodGet, "/sessions", "", 501},
		{"unknown resource", http.MethodGet, "/other/" + fakeID + "/lifecycle", "", 501},
		{"unsupported operation", http.MethodPost, path + "/fork", `{}`, 501},
		{"malformed send", http.MethodPost, path + "/send", `{`, 400},
		{"malformed abort", http.MethodPost, path + "/abort", `{`, 400},
		{"malformed history receipt", http.MethodPost, path + "/history-confirmed", `{`, 400},
		{"abort idle is a no-op", http.MethodPost, path + "/abort", `{}`, 204},
		{"cannot stop a background task", http.MethodPost, path + "/abort", `{"TaskID":"background"}`, 501},
		{"unsupported shell", http.MethodPost, path + "/send", `{"Message":" !pwd"}`, 501},
		{"empty prompt", http.MethodPost, path + "/send", `{"Message":"  "}`, 400},
		{"oversized prompt", http.MethodPost, path + "/send", `{"Message":"` + strings.Repeat("a", maxTextBytes+1) + `"}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call(t, b, tc.method, tc.path, tc.body, tc.status, nil)
		})
	}
	t.Run("request racing with admission", func(t *testing.T) {
		s.op.Lock()
		defer s.op.Unlock()
		call(t, b, http.MethodPost, path+"/send", `{"Message":"hello"}`, 409, nil)
		call(t, b, http.MethodPost, path+"/abort", `{}`, 409, nil)
	})
	t.Run("history backpressure", func(t *testing.T) {
		for i := range maxRetainedTurns {
			s.retained = append(s.retained, settledTurn{prefix: fmt.Sprint(i), baseline: baseline{known: true},
				view: []messageView{{id: fmt.Sprint(i), role: "user", text: "hello"}}, settled: time.Now()})
		}
		defer func() { s.retained = nil }()
		var failure providerprotocol.Error
		call(t, b, http.MethodPost, path+"/send", `{"Message":"hello"}`, 409, &failure)
		if !strings.Contains(failure.Message, "history has not caught up") {
			t.Fatalf("send conflict = %+v", failure)
		}
	})
	var state platforms.SessionLifecycle
	call(t, b, http.MethodGet, path+"/lifecycle", "", 200, &state)
	if s.client != nil || b.sup.Active(fakeID) || state.Status != db.StatusDone || state.LatestMessageID != "" {
		t.Fatalf("rejected requests changed the session: %+v", state)
	}
}

func TestAllocationFailureDistinguishesSafeRetry(t *testing.T) {
	opts := testOptions(t)
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"malformed request", `{`, 400},
		{"relative workspace", `{"Directory":"relative"}`, 400},
		{"unsupported reasoning selection", `{"Creation":{"Reasoning":"high"}}`, 501},
		{"missing binary", `{}`, 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var failure providerprotocol.Error
			call(t, b, http.MethodPost, "/sessions", tc.body, tc.status, &failure)
			if failure.Code != providerprotocol.CodeCreationRejected {
				t.Fatalf("pre-allocation failure = %+v", failure)
			}
		})
	}
	installFakeAgent(t, opts)
	for _, scenario := range []string{"rpc-error", "invalid-id"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("OCMAN_FAKE_AGY_ALLOCATION", scenario)
			var failure providerprotocol.Error
			call(t, b, http.MethodPost, "/sessions", `{}`, 500, &failure)
			if failure.Code == providerprotocol.CodeCreationRejected {
				t.Fatalf("native allocation failure was marked safe to retry: %+v", failure)
			}
			if len(b.sessions) != 0 {
				t.Fatalf("allocation failure published a session: %+v", b.sessions)
			}
		})
	}
	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, &created)
	if created.ID != fakeID {
		t.Fatalf("created = %+v", created)
	}
	owner := b.get(fakeID)
	var failure providerprotocol.Error
	call(t, b, http.MethodPost, "/sessions", `{}`, 500, &failure)
	if failure.Code != "" || !strings.Contains(failure.Message, "recording Antigravity session") || b.get(fakeID) != owner {
		t.Fatalf("duplicate native allocation replaced or misreported existing ownership: %+v", failure)
	}

	path := "/sessions/" + fakeID
	call(t, b, http.MethodPost, path+"/send", `{"Message":"rpc-error"}`, 204, nil)
	waitStatus(t, b, db.StatusError)
	var state platforms.SessionLifecycle
	call(t, b, http.MethodGet, path+"/lifecycle", "", 200, &state)
	if state.LatestMessageRole != "user" || state.LatestMessageID == "" || b.sup.Active(fakeID) {
		t.Fatalf("failed turn did not settle with its submitted user message: %+v", state)
	}
}

func TestBindingsRejectInvalidOwnershipOnRestore(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		symlink    bool
	}{
		{name: "malformed JSON", data: `{`},
		{name: "relative directory", data: `{"directory":"relative","created":12}`},
		{name: "missing creation time", data: `{"directory":"/workspace"}`},
		{name: "oversized file", data: strings.Repeat(" ", 64<<10+1)},
		{name: "symlink to valid file", data: `{"directory":"/workspace","created":12}`, symlink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := testOptions(t)
			b, stop := testBackend(t, opts)
			stop()
			path := filepath.Join(b.bindings, fakeID+".json")
			target := path
			if tc.symlink {
				target = filepath.Join(opts.Dir, "regular-binding")
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(target, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			if owned, err := ManagedSession(opts.StateDir, opts.Root, fakeID); owned || err == nil {
				t.Fatalf("invalid ownership accepted: owned=%v err=%v", owned, err)
			}
			if reopened, lock, err := open(t.Context(), opts); err == nil {
				reopened.stop()
				_ = lock.Close()
				t.Fatal("opened backend with an invalid ownership record")
			}
			if err := os.Rename(path, path+".quarantine"); err != nil {
				t.Fatal(err)
			}
			_, shutdown := testBackend(t, opts) // Failed restore must release the writer lock.
			shutdown()
		})
	}
}

func TestRunRejectsInvalidStartup(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		change        func(*testing.T, *Options) string
	}{
		{"relative state path", "absolute", func(_ *testing.T, opts *Options) string { opts.StateDir = "relative"; return "" }},
		{"filesystem root", "application data directory", func(_ *testing.T, opts *Options) string { opts.Root = "/"; return "" }},
		{"socket parent does not exist", "", func(_ *testing.T, opts *Options) string {
			return filepath.Join(opts.Dir, "missing", "s.sock")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := testOptions(t)
			socket := tc.change(t, &opts)
			ctx, cancel := context.WithCancel(t.Context())
			cancel() // A regression that starts serving must not hang this test.
			if err := Run(ctx, opts, socket); err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("Run error = %v, want failure containing %q", err, tc.message)
			}
			if socket != "" {
				_, stop := testBackend(t, opts) // Failed listen must release the writer lock.
				stop()
			}
		})
	}
	if owned, err := ManagedSession("relative", "/workspace", fakeID); owned || err == nil {
		t.Fatalf("relative state path: managed=%v, error=%v", owned, err)
	}
	if owned, err := ManagedSession(t.TempDir(), filepath.Join(t.TempDir(), "missing"), fakeID); owned || err != nil {
		t.Fatalf("missing root: managed=%v, error=%v", owned, err)
	}
	if owned, err := ManagedSession("relative", "relative", "not-a-uuid"); owned || err != nil {
		t.Fatalf("invalid ID: managed=%v, error=%v", owned, err)
	}
}

func TestValidID(t *testing.T) {
	for id, want := range map[string]bool{
		fakeID: true, "session-261231-123524-1itc": true,
		"": false, "session-": false, "session--1": false, "session-1-": false, "session-A": false, "session-1/../x": false,
		"session-1\n": false, "other-1": false, strings.ToUpper(fakeID): false, "session-" + strings.Repeat("a", 121): false,
	} {
		if got := ValidID(id); got != want {
			t.Errorf("ValidID(%q) = %v", id, got)
		}
	}
}
