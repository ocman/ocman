package local

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/ocman/ocman/internal/gitexec"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
)

func TestAutomaticWorktreeWithoutCommitsDoesNotLaunch(t *testing.T) {
	repo := t.TempDir()
	ctx := context.Background()
	if out, err := gitexec.Command(ctx, "-C", repo, "init", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("init: %v: %s", err, out)
	}
	rt := &fakeRuntime{endpoint: "http://127.0.0.1:4242"}
	h := New(Deps{Runtime: rt})
	_, err := h.CreateWorktreeSession(ctx, hostsvc.WorktreeSessionRequest{ProjectDir: repo, AutoName: true})
	if err == nil || !strings.Contains(err.Error(), "no usable commit") {
		t.Errorf("error = %v, want no usable commit", err)
	}
	if rt.launchCount() != 0 {
		t.Errorf("launched %d instances for an ineligible repository", rt.launchCount())
	}
}

func TestWorktreeNamingWarningLinksSessionAndHelper(t *testing.T) {
	for _, afterCreate := range []bool{false, true} {
		t.Run(map[bool]string{false: "before helper", true: "after helper"}[afterCreate], func(t *testing.T) {
			const sessionID, helperID = "ocm_worktree", "ses_naming_helper"
			logger := log.StandardLogger()
			oldHooks := logger.ReplaceHooks(make(log.LevelHooks))
			t.Cleanup(func() { logger.ReplaceHooks(oldHooks) })
			hook := logtest.NewGlobal()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/config":
					_, _ = io.WriteString(w, `{}`)
				case "/session":
					if !afterCreate {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					_, _ = io.WriteString(w, `{"id":"ses_naming_helper"}`)
				case "/session/ses_naming_helper/message":
					// The error text need not contain the helper ID.
					_, _ = io.WriteString(w, `invalid JSON`)
				default:
					w.WriteHeader(http.StatusNoContent)
				}
			}))
			defer srv.Close()
			h := New(Deps{
				Runtime: &fakeRuntime{endpoint: srv.URL},
				CreateSession: func(context.Context, platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
					return &platforms.CreateSessionResponse{ID: sessionID}, nil
				},
			})
			res, err := h.CreateWorktreeSession(t.Context(), hostsvc.WorktreeSessionRequest{
				ProjectDir: initRepo(t), AutoName: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			h.background.Wait()
			for _, entry := range hook.AllEntries() {
				if entry.Message != "worktree: keeping provisional name" {
					continue
				}
				if entry.Data["session_id"] != sessionID || entry.Data["branch"] != res.Branch {
					t.Errorf("warning lacks session or branch: %v", entry.Data)
				}
				if got, ok := entry.Data["helper_session_id"]; ok != afterCreate || (ok && got != helperID) {
					t.Errorf("warning helper_session_id = %v (present: %t)", got, ok)
				}
				return
			}
			t.Fatal("no provisional-name warning")
		})
	}
}

// TestLocalHost_CreateWorktreeSession proves the #268 wiring: /wt creates
// the worktree, ensures the project's single opencode instance (reusing
// the already-running one — no launch, no per-worktree tmux window), and
// creates an in-app session rooted at the worktree on that instance's
// port. Every step is reported on the request's context, so the new
// conversation can show the instance and checkout in parallel. The
// worktree is then removed.
func TestLocalHost_CreateWorktreeSession(t *testing.T) {
	repo := initRepo(t)
	var mu sync.Mutex
	got := map[string][]string{}
	ctx := hostsvc.WithProgress(context.Background(), func(step, state string) {
		mu.Lock()
		got[step] = append(got[step], state)
		mu.Unlock()
	})
	var gotDirectory, gotPort string
	h := New(Deps{
		// The project instance launches on port 4242 and is healthy, so
		// CreateSession is created against it.
		Runtime: &fakeRuntime{endpoint: "http://127.0.0.1:4242"},
		CreateSession: func(_ context.Context, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
			gotDirectory, gotPort = req.Directory, req.Port
			return &platforms.CreateSessionResponse{ID: "ses_worktree"}, nil
		},
	})
	res, err := h.CreateWorktreeSession(ctx, hostsvc.WorktreeSessionRequest{
		ProjectDir: repo, Branch: "feature", NewBranch: true, BaseRef: "main",
	})
	if err != nil {
		t.Fatalf("CreateWorktreeSession: %v", err)
	}
	if res.SessionID != "ses_worktree" {
		t.Errorf("SessionID = %q; want ses_worktree", res.SessionID)
	}
	if res.Branch != "feature" || res.WorktreePath == "" {
		t.Fatalf("unexpected result: %+v", res)
	}
	// The in-app session must be created against the worktree path on the
	// ensured instance's port.
	if gotDirectory != res.WorktreePath {
		t.Errorf("CreateSession directory = %q; want worktree path %q", gotDirectory, res.WorktreePath)
	}
	if gotPort != "4242" {
		t.Errorf("CreateSession port = %q; want ensured port 4242", gotPort)
	}
	for _, step := range []string{hostsvc.StepPlatform, hostsvc.StepWorktree, hostsvc.StepSession} {
		if strings.Join(got[step], ",") != "active,done" {
			t.Errorf("%s = %v, want active,done", step, got[step])
		}
	}

	if err := h.RemoveWorktree(context.Background(), hostsvc.RemoveWorktreeRequest{
		Dir: repo, Path: res.WorktreePath,
	}); err != nil {
		t.Fatalf("RemoveWorktree: %v", err)
	}
}
