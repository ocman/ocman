package prworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
)

const unlinkBody = `{"remote":{"host":"github.com","type":"github","repo":"team/repo"},"number":1}`

func (x *refreshFixture) unlinkAll(t *testing.T, body string, want int) []string {
	t.Helper()
	w := moduletest.Do(moduletest.Mount(x.m), http.MethodPost, "/api/pull-requests/unlink", body, "")
	if w.Code != want {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var reply struct {
		FailedMachines []string `json:"failedMachines"`
	}
	if want == http.StatusOK && (json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.FailedMachines == nil) {
		t.Fatalf("reply %s", w.Body)
	}
	return reply.FailedMachines
}

func (x *refreshFixture) linkedTo(t *testing.T) []string {
	t.Helper()
	links, err := x.m.links(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	sessions := []string{}
	for _, l := range links {
		sessions = append(sessions, l.SessionID)
	}
	return sessions
}

func TestUnlinkAllRemovesEveryLocalLink(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "s1", 1, func(l *Link) { l.Watching = true })
	x.store(t, "s2", 1, func(l *Link) { l.Remote.Repo = "Team/Repo" })
	x.store(t, "other-pr", 2)
	x.store(t, "other-repo", 1, func(l *Link) { l.Remote.Repo = "team/else" })
	// A deleted session cannot be resolved, but its link still has to go.
	x.m.d.Target = func(w http.ResponseWriter, _ *http.Request, _ string) (Target, bool) {
		http.Error(w, "Session unavailable", http.StatusNotFound)
		return Target{}, false
	}
	start := &watchStart{link: Link{SessionID: "s1", Number: 1, Remote: forge.Remote{Host: "github.com", Repo: "team/repo"}}}
	x.m.starts[start] = struct{}{}
	if failed := x.unlinkAll(t, unlinkBody, http.StatusOK); len(failed) != 0 {
		t.Fatalf("failed=%v", failed)
	}
	if left := x.linkedTo(t); !slices.Equal(left, []string{"other-repo", "other-pr"}) {
		t.Fatalf("left=%v", left)
	}
	slices.Sort(x.changed)
	if !start.stopped || !slices.Equal(x.changed, []string{"s1", "s2"}) {
		t.Fatalf("stopped=%v changed=%v", start.stopped, x.changed)
	}
	for _, session := range []string{"s1", "s2"} {
		if skip, err := x.m.skipCreated(t.Context(), session, prRef{"github.com", "team/repo", 1}); err != nil || !skip {
			t.Fatalf("%s would be linked again: %v %v", session, skip, err)
		}
	}
	x.unlinkAll(t, unlinkBody, http.StatusOK)
}

func TestUnlinkAllRejectsInvalidRequestsAndFailures(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "s1", 1)
	for _, body := range []string{`{`, `{"number":1}`, `{"remote":{"host":"github.com","repo":"team/repo"}}`, `{"remote":{"host":"github.com","repo":"bad"},"number":1}`} {
		x.unlinkAll(t, body, http.StatusBadRequest)
	}
	x.m.d.SidebarLinks = func(string) ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus) { return nil, "" }
	x.m.d.Machines = func(context.Context) ([]Machine, error) { return nil, errors.New("database closed") }
	x.unlinkAll(t, unlinkBody, http.StatusInternalServerError)
	if left := x.linkedTo(t); len(left) != 1 {
		t.Fatalf("left=%v", left)
	}
	x.m.d.Machines = nil
	if _, err := x.m.d.DB.SQL().Exec(`DROP TABLE pr_workflow_import`); err != nil {
		t.Fatal(err)
	}
	x.unlinkAll(t, unlinkBody, http.StatusInternalServerError)
	if left := x.linkedTo(t); len(left) != 1 {
		t.Fatalf("removed without a receipt: %v", left)
	}
}

func TestUnlinkAllReachesConnectedMachines(t *testing.T) {
	t.Parallel()
	hub, box := newRefreshFixture(t), newRefreshFixture(t)
	hub.store(t, "s1", 1)
	box.store(t, "r1", 1)
	box.store(t, "r2", 1)
	box.store(t, "r3", 2)
	box.store(t, "elsewhere", 1)
	box.m.d.Platform = platformOf("opencode", map[string]string{"elsewhere": "claude"})
	hub.m.d.Machines = func(context.Context) ([]Machine, error) {
		return []Machine{{ID: "box", Name: "Box", Platforms: []string{"r-box:opencode"}}, {ID: "old", Name: "Old", Platforms: []string{"r-old:opencode"}},
			{ID: "gone", Name: "Gone", Platforms: []string{"r-gone:opencode"}}, {ID: "none", Name: "None", Platforms: []string{"r-none:opencode"}}, {ID: "off", Name: "Off"}}, nil
	}
	hub.m.d.SidebarLinks = func(platform string) ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus) {
		number := 1
		if platform == "r-none:opencode" {
			number = 2
		}
		return []platforms.PullRequestSidebarLink{{SessionID: "r1", Number: number, Remote: forge.Remote{Host: "github.com", Type: forge.RemoteTypeGitHub, Repo: "Team/Repo"}}}, platforms.PRSidebarReady
	}
	hub.m.d.Remote = func(target Target) (platforms.PullRequestWorkflow, error) {
		switch target.Platform {
		case "r-box:opencode":
			return &workflowBridge{owner: box.fixture}, nil
		case "r-old:opencode":
			return outdatedOwner{}, nil
		case "r-gone:opencode":
			return nil, platforms.ErrRemoteOffline
		}
		t.Errorf("asked %s, which does not have the PR", target.Platform)
		return nil, nil
	}
	if failed := hub.unlinkAll(t, unlinkBody, http.StatusOK); !slices.Equal(failed, []string{"Old", "Gone"}) {
		t.Fatalf("failed=%v", failed)
	}
	if left := hub.linkedTo(t); len(left) != 0 {
		t.Fatalf("hub left=%v", left)
	}
	if left := box.linkedTo(t); !slices.Equal(left, []string{"elsewhere", "r3"}) {
		t.Fatalf("box left=%v", left)
	}
}

// outdatedOwner answers like a version without unlink-all.
type outdatedOwner struct{}

func (outdatedOwner) PullRequestOperation(context.Context, platforms.PullRequestRequest) (platforms.PullRequestResponse, error) {
	return platforms.PullRequestResponse{Status: http.StatusBadRequest, Body: []byte("Unknown PR operation")}, nil
}

func TestUnlinkAllOperationReportsFailures(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "s1", 1)
	run := func(body string) int {
		return x.m.Operation(t.Context(), "opencode", platforms.PullRequestRequest{Operation: "unlink-all", Body: []byte(body)}).Status
	}
	if got := run(`{}`); got != http.StatusBadRequest {
		t.Fatalf("invalid: %d", got)
	}
	x.m.d.Platform = func(context.Context, string) (string, error) { return "", errors.New("unreadable") }
	if got := run(unlinkBody); got != http.StatusInternalServerError || len(x.linkedTo(t)) != 1 {
		t.Fatalf("unknown platform: %d", got)
	}
}
