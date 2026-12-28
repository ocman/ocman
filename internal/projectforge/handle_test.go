package projectforge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
)

func TestLaunchRefusesChangedUpstream(t *testing.T) {
	m := NewModule(Deps{Owner: func(http.ResponseWriter, string, string) (hostsvc.Host, bool) {
		return &fakeHost{upstreams: githubUpstreams("/repo")}, true
	}})
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/project/handle", strings.NewReader(`{
		"dir":"/repo","remote":"origin","remoteId":"box","type":"pr","number":42,"mode":"session",
		"repository":{"host":"github.com","repo":"alice/previous"}
	}`))
	moduletest.Mount(m).ServeHTTP(w, r)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"upstream_changed"`) {
		t.Fatalf("launch = %d %s", w.Code, w.Body)
	}
}

type worktreeHost struct {
	hostsvc.Host
	got       hostsvc.WorktreeSessionRequest
	worktrees []git.Worktree
	listErr   error
}

func (h *worktreeHost) ListWorktrees(context.Context, string) ([]git.Worktree, error) {
	return h.worktrees, h.listErr
}

func (h *worktreeHost) RemoteID() string { return "" }
func (h *worktreeHost) CreateWorktreeSession(_ context.Context, req hostsvc.WorktreeSessionRequest) (*hostsvc.WorktreeSessionResult, error) {
	h.got = req
	return &hostsvc.WorktreeSessionResult{SessionID: "s1", WorktreePath: "/wt", Branch: req.Branch}, nil
}

type nopSessions struct{}

func (nopSessions) Create(context.Context, string, platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
	return nil, nil
}
func (nopSessions) SendMessage(context.Context, string, platforms.SendMessageRequest) error {
	return nil
}

func (h *worktreeHost) EnsureRuntime(context.Context, string, string) (*hostsvc.EnsureRuntimeResult, error) {
	return nil, errors.New("provider launch failed")
}

type countingSessions struct {
	nopSessions
	creates int
	dir     string
}

func (s *countingSessions) Create(_ context.Context, _ string, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
	s.creates++
	s.dir = req.Directory
	return &platforms.CreateSessionResponse{ID: "child"}, nil
}

// A provider whose runtime fails to launch gets no session; OpenCode keeps
// its old best-effort behaviour (the adapter finds an instance itself).
func TestLaunchSessionStopsOnProviderRuntimeFailure(t *testing.T) {
	for platform, wantCreates := range map[string]int{"claudecode": 0, "opencode": 1} {
		m := newTestModule()
		sessions := &countingSessions{}
		m.Sessions = sessions
		w := httptest.NewRecorder()
		m.launchSession(w, httptest.NewRequest(http.MethodPost, "/", nil), handleRequest{Dir: "/repo"}, &worktreeHost{}, platform, "go", nil)
		if sessions.creates != wantCreates || (wantCreates == 0) != (w.Code != http.StatusOK) {
			t.Fatalf("%s: creates = %d, status %d", platform, sessions.creates, w.Code)
		}
	}
}

// The active session may be in another checkout than the one on the PR branch,
// and git refuses to check a branch out twice.
func TestLaunchWorktreeReusesPRCheckout(t *testing.T) {
	same := &forge.PR{Branch: "feat/x", Status: "open", HeadSHA: "abc"}
	fork := &forge.PR{Branch: "main", Status: "open", HeadSHA: "abc", CrossFork: true}
	main := git.Worktree{Path: "/repo", Branch: "main", Head: "base", Main: true}
	for _, tc := range []struct {
		name      string
		pr        *forge.PR
		worktrees []git.Worktree
		listErr   error
		wantDir   string // empty: no reuse
		wantCode  int
	}{
		{"primary checkout", same, []git.Worktree{{Path: "/repo", Branch: "feat/x", Head: "old", Main: true}}, nil, "/repo", 200},
		{"sibling", same, []git.Worktree{main, {Path: "/wt/x", Branch: "feat/x"}}, nil, "/wt/x", 200},
		{"not checked out", same, []git.Worktree{main}, nil, "", 200},
		{"unknown checkouts", same, nil, errors.New("offline"), "", 200},
		{"fork at the PR head", fork, []git.Worktree{main, {Path: "/wt/pr", Branch: "ocman/pr-42", Head: "abc"}}, nil, "/wt/pr", 200},
		{"fork at another head", fork, []git.Worktree{main, {Path: "/wt/pr", Branch: "ocman/pr-42", Head: "other"}}, nil, "", 409},
		{"fork sharing a branch name", fork, []git.Worktree{main}, nil, "", 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModule()
			sessions := &countingSessions{}
			m.Sessions = sessions
			host := &worktreeHost{worktrees: tc.worktrees, listErr: tc.listErr}
			w := httptest.NewRecorder()
			req := handleRequest{Dir: "/wt/active", Type: "pr", Number: 42, Mode: "worktree", Action: "feedback"}
			m.launchWorktree(w, httptest.NewRequest(http.MethodPost, "/", nil), req, host, "opencode", forge.Remote{}, nil, "/repo", "go", nil, tc.pr)
			if w.Code != tc.wantCode || sessions.dir != tc.wantDir {
				t.Fatalf("launch = %d in %q: %s", w.Code, sessions.dir, w.Body)
			}
			if created := host.got.Branch != ""; created != (tc.wantDir == "" && tc.wantCode == 200) {
				t.Fatalf("worktree request = %+v", host.got)
			}
			if tc.wantDir != "" && !strings.Contains(w.Body.String(), `"worktreePath":"`+tc.wantDir+`"`) {
				t.Fatalf("response = %s", w.Body)
			}
		})
	}
}

func TestLaunchRefusesFixForClosedPR(t *testing.T) {
	for _, status := range []string{"open", "draft", "merged", "closed"} {
		for action, fix := range map[string]bool{"": false, "handle": false, "review": false, "feedback": true, "checks": true, "conflicts": true} {
			w := httptest.NewRecorder()
			want := fix && (status == "merged" || status == "closed")
			if got := rejectClosedFix(w, handleRequest{Action: action}, &forge.PR{Status: status}); got != want || (w.Code == http.StatusConflict) != want {
				t.Errorf("%s on %s PR: rejected = %v, status %d", action, status, got, w.Code)
			}
		}
	}
	if rejectClosedFix(httptest.NewRecorder(), handleRequest{Action: "checks"}, nil) {
		t.Error("rejected a PR with unknown state")
	}
}

type failingSend struct {
	nopSessions
	err error
}

func (s failingSend) SendMessage(context.Context, string, platforms.SendMessageRequest) error {
	return s.err
}

// "Not sent" invites a second prompt, so an unconfirmed one must not say it.
func TestLaunchReportsAnUnconfirmedFirstPrompt(t *testing.T) {
	for want, err := range map[string]error{
		httpx.UnconfirmedDelivery:     fmt.Errorf("send: %w", platforms.ErrDeliveryUnconfirmed),
		"initial prompt was not sent": errors.New("refused"),
	} {
		response := map[string]interface{}{}
		NewModule(Deps{Sessions: failingSend{err: err}}).sendPrompt(t.Context(), handleRequest{}, "opencode", "s1", "go", response)
		if response["promptError"] != want {
			t.Errorf("after %v: promptError = %v, want %q", err, response["promptError"], want)
		}
	}
}
