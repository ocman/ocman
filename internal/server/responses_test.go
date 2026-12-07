package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/queuesvc"
	"github.com/ocman/ocman/internal/testutil"
)

func TestQueueAdmissionErrorsAreBadRequests(t *testing.T) {
	for _, err := range []error{queuesvc.ErrEmptyMessage, fmt.Errorf("%w: wrong platform", queuesvc.ErrModelPlatform)} {
		w := httptest.NewRecorder()
		writeSessionSvcError(w, "queueing message", err)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%v: status = %d", err, w.Code)
		}
	}
}

func TestRunningLocalGitDiffCancellation(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"rev-parse", "diff"} {
		t.Run(command, func(t *testing.T) {
			srv := testServer(t)
			dir := t.TempDir()
			gitInitForServerTest(t, dir)
			bin := t.TempDir()
			started := filepath.Join(bin, "started")
			// Block inside the subprocess, not a Host stub. Other commands
			// still use real git so the complete local diff path runs.
			script := fmt.Sprintf("#!/bin/sh\nif [ \"$3\" = %q ]; then\n  touch %q\n  exec sleep 30\nfi\nexec %q \"$@\"\n", command, started, realGit)
			testutil.WriteScript(t, filepath.Join(bin, "git"), script)
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req := httptest.NewRequest(http.MethodGet, "/api/git/diff?dir="+dir+"&fresh=1", nil).WithContext(ctx)
			w := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				srv.handleGitDiff(w, req)
				close(done)
			}()
			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, err := os.Stat(started); err == nil {
					break
				}
				if time.Now().After(deadline) {
					cancel()
					<-done
					t.Fatal("git subprocess did not reach the blocking command")
				}
				time.Sleep(5 * time.Millisecond)
			}
			cancel()
			<-done
			if w.Code != 499 {
				t.Fatalf("status = %d, want 499; body=%s", w.Code, w.Body)
			}
		})
	}
}

type failedGitDiffHost struct {
	hostsvc.Host
	err error
}

func (h *failedGitDiffHost) GitDiff(context.Context, string, hostsvc.GitDiffOptions) (*git.Diff, error) {
	return nil, h.err
}

func TestReadHandlersClassifyCancellation(t *testing.T) {
	for _, route := range []string{"/api/sessions", "/api/sessions/notify", "/api/inbox", "/api/git/diff?dir=/repo"} {
		t.Run(route, func(t *testing.T) {
			srv, _ := newSessionsTestServer(t)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			req := httptest.NewRequest(http.MethodGet, route, nil).WithContext(ctx)
			var handler http.HandlerFunc
			switch route {
			case "/api/sessions":
				handler = srv.handleSessions
			case "/api/sessions/notify":
				handler = srv.handleSessionsNotify
			case "/api/inbox":
				handler = srv.serveInbox
			case "/api/git/diff?dir=/repo":
				srv.hostRouter = hostsvc.NewRouter(&failedGitDiffHost{err: fmt.Errorf("git diff: %w", ctx.Err())})
				handler = srv.handleGitDiff
			}
			w := httptest.NewRecorder()
			handler(w, req)
			if w.Code != 499 {
				t.Fatalf("status = %d, want 499; body=%s", w.Code, w.Body)
			}
		})
	}
}

func TestHostReadDeadlinesRemainGatewayErrors(t *testing.T) {
	srv, _ := newSessionsTestServer(t)
	for _, route := range []string{"/api/git/diff?dir=/repo"} {
		t.Run(route, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, route, nil)
			srv.hostRouter = hostsvc.NewRouter(&failedGitDiffHost{err: context.DeadlineExceeded})
			srv.handleGitDiff(w, req)
			if w.Code != http.StatusBadGateway {
				t.Fatalf("status = %d, want 502; body=%s", w.Code, w.Body)
			}
		})
	}
}
