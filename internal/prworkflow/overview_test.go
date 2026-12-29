package prworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
)

type overviewForge struct {
	forge.Forge
	mu       sync.Mutex
	prs      map[int]forge.PR
	checks   forge.CIStatus
	rl       forge.RateLimit
	err      error
	checkErr error
	userErr  error
	looked   []int
	onLookup func()
	checked  []string
}

func (f *overviewForge) CurrentUser(context.Context) (forge.CurrentUser, error) {
	return forge.CurrentUser{Login: "me"}, f.userErr
}

func (f *overviewForge) LookupPR(_ context.Context, _ string, n int) (forge.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.looked = append(f.looked, n)
	if f.onLookup != nil {
		f.onLookup()
	}
	return f.prs[n], f.err
}

func (f *overviewForge) Checks(_ context.Context, _, sha string) (forge.CIStatus, forge.RateLimit, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checked = append(f.checked, sha)
	return f.checks, f.rl, f.checkErr
}

type overviewFixture struct {
	*refreshFixture
	of   *overviewForge
	done chan struct{}
}

type overviewReply struct {
	PullRequests        []overviewPR `json:"pullRequests"`
	UnavailableMachines []string     `json:"unavailableMachines"`
	Refreshing          bool         `json:"refreshing"`
}

func newOverviewFixture(t *testing.T) *overviewFixture {
	t.Helper()
	t.Parallel()
	x := &overviewFixture{refreshFixture: newRefreshFixture(t), done: make(chan struct{}, 10)}
	x.of = &overviewForge{prs: map[int]forge.PR{}, checks: forge.CIStatus{State: forge.CIStateSuccess, Checks: []forge.Check{{Name: "build", State: forge.CIStateSuccess}}}}
	x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return x.of, true }
	x.m.d.SessionTitle = func(_ context.Context, _, id string) string { return "Title of " + id }
	x.m.d.MetadataUpdated = func([]Link) { x.done <- struct{}{} }
	t.Cleanup(x.m.sidebar.workers.Close)
	return x
}

func (x *overviewFixture) pr(n int, status string, age time.Duration) forge.PR {
	pr := refreshPR(n, status)
	pr.HeadSHA, pr.UpdatedAt = "abc", x.now.Add(-age)
	return pr
}

// add links an open PR and gives the forge the same version of it.
func (x *overviewFixture) add(t *testing.T, session string, n int, age time.Duration) {
	t.Helper()
	x.of.prs[n] = x.pr(n, "open", age)
	x.store(t, session, n, func(l *Link) { l.PR = x.of.prs[n] })
}

func (x *overviewFixture) read(t *testing.T, query string) overviewReply {
	t.Helper()
	w := moduletest.Do(moduletest.Mount(x.m), http.MethodGet, "/api/pull-requests"+query, "", "")
	var reply overviewReply
	if err := json.Unmarshal(w.Body.Bytes(), &reply); w.Code != http.StatusOK || err != nil {
		t.Fatalf("%d %s %v", w.Code, w.Body, err)
	}
	return reply
}

// settle reads the overview and waits for the refresh it starts, if any.
func (x *overviewFixture) settle(t *testing.T, query string) {
	t.Helper()
	if !x.read(t, query).Refreshing {
		return
	}
	select {
	case <-x.done:
	case <-time.After(10 * time.Second):
		t.Fatal("refresh never finished")
	}
}

func (x *overviewFixture) reset() { x.of.looked, x.of.checked = nil, nil }

func TestOverviewGroupsSessionsAndRefreshesInTheBackground(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Hour)
	x.add(t, "s2", 1, time.Hour)
	x.add(t, "s3", 2, time.Minute)
	x.add(t, "s4", 3, time.Hour)
	x.of.prs[3] = x.pr(3, "merged", 0)
	x.store(t, "s5", 4, func(l *Link) { l.PR.Status = "closed" })

	first := x.read(t, "")
	if !first.Refreshing || len(first.PullRequests) != 3 || first.PullRequests[0].Number != 2 || first.PullRequests[0].Checks != nil {
		t.Fatalf("first read must answer from saved state, newest first: %+v", first)
	}
	<-x.done
	got := x.read(t, "")
	if got.Refreshing || len(got.PullRequests) != 2 {
		t.Fatalf("merged PR kept or refresh repeated: %+v", got)
	}
	shared := got.PullRequests[1]
	if len(shared.Sessions) != 2 || shared.Sessions[0].Title != "Title of s1" || shared.Sessions[1].SessionID != "s2" || shared.PR.Body != "" {
		t.Fatalf("shared PR: %+v", shared)
	}
	if c := shared.Checks; c == nil || c.State != forge.CIStateSuccess || c.Total != 1 || c.Done != 1 {
		t.Fatalf("checks: %+v", shared.Checks)
	}
	if status := x.saved(t, "s4").Status; status != "merged" {
		t.Fatalf("merge found by the overview was not saved: %q", status)
	}
	if len(x.of.checked) != 2 {
		t.Fatalf("a merged PR needs no checks: %v", x.of.checked)
	}
}

func TestOverviewRereadsByAge(t *testing.T) {
	for _, tc := range []struct {
		name          string
		state         forge.CIState
		age, wait     time.Duration
		query         string
		looks, checks int
	}{
		{"running checks soon", forge.CIStatePending, time.Hour, time.Minute, "", 0, 1},
		{"failed checks after five minutes", forge.CIStateFailure, time.Hour, 6 * time.Minute, "", 1, 1},
		{"passed checks later", forge.CIStateSuccess, time.Hour, 6 * time.Minute, "", 1, 0},
		{"passed checks eventually", forge.CIStateSuccess, time.Hour, 16 * time.Minute, "", 1, 1},
		{"stale PRs rarely", forge.CIStateFailure, 30 * 24 * time.Hour, 20 * time.Minute, "", 0, 0},
		{"explicit refresh", forge.CIStateSuccess, time.Hour, 20 * time.Second, "?refresh=true", 1, 1},
		{"repeated explicit refresh", forge.CIStateSuccess, time.Hour, 5 * time.Second, "?refresh=true", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newOverviewFixture(t)
			x.add(t, "s1", 1, tc.age)
			x.of.checks = forge.CIStatus{State: tc.state, Checks: []forge.Check{{Name: "build", State: tc.state}}}
			x.settle(t, "")
			x.reset()
			x.now = x.now.Add(tc.wait)
			x.settle(t, tc.query)
			if len(x.of.looked) != tc.looks || len(x.of.checked) != tc.checks {
				t.Fatalf("lookups=%v checks=%v", x.of.looked, x.of.checked)
			}
		})
	}
}

func TestOverviewReadsChecksOfANewHead(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Hour)
	x.settle(t, "")
	next := x.pr(1, "open", 0)
	next.HeadSHA = "def"
	x.of.prs[1] = next
	x.reset()
	x.now = x.now.Add(6 * time.Minute)
	x.settle(t, "")
	if !slices.Equal(x.of.checked, []string{"def"}) || x.read(t, "").PullRequests[0].Checks == nil {
		t.Fatalf("checks read for %v", x.of.checked)
	}
}

func TestOverviewFailures(t *testing.T) {
	limited := forge.RateLimit{Limited: true}
	for _, tc := range []struct {
		name          string
		set           func(*overviewForge)
		looks, checks int
		paused        bool
	}{
		{"not signed in", func(f *overviewForge) { f.userErr = forge.ErrUnauthenticated }, 0, 0, false},
		{"host down", func(f *overviewForge) { f.err = errors.New("timeout") }, 1, 0, false},
		{"missing PR", func(f *overviewForge) { f.err = &forgehttp.ResponseError{Status: http.StatusNotFound} }, 2, 2, false},
		{"rate limited lookup", func(f *overviewForge) {
			f.err = &forgehttp.ResponseError{Status: http.StatusTooManyRequests, RateLimit: limited}
		}, 1, 0, true},
		{"rate limited checks", func(f *overviewForge) { f.rl = limited }, 1, 1, true},
		{"checks failed", func(f *overviewForge) { f.checkErr = errors.New("timeout") }, 1, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newOverviewFixture(t)
			x.add(t, "s1", 1, time.Hour)
			x.add(t, "s2", 2, time.Hour)
			tc.set(x.of)
			x.settle(t, "")
			if len(x.of.looked) != tc.looks || len(x.of.checked) != tc.checks {
				t.Fatalf("lookups=%v checks=%v", x.of.looked, x.of.checked)
			}
			// An open page must not retry in a loop, and keeps its rows.
			if again := x.read(t, ""); again.Refreshing || len(again.PullRequests) != 2 {
				t.Fatalf("after a failure: %+v", again)
			}
			if got := x.m.pausedUntil("github/github.com").After(x.now); got != tc.paused {
				t.Fatalf("paused=%v want %v", got, tc.paused)
			}
		})
	}
}

func TestOverviewKeepsChecksWhenARereadFails(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Hour)
	x.of.checks.State = forge.CIStatePending
	x.of.checks.Checks = append(x.of.checks.Checks, forge.Check{Name: "e2e", State: forge.CIStateFailure}, forge.Check{Name: "slow", State: forge.CIStatePending})
	x.settle(t, "")
	x.of.checkErr = errors.New("timeout")
	x.now = x.now.Add(time.Minute)
	x.settle(t, "")
	c := x.read(t, "").PullRequests[0].Checks
	if c == nil || c.Total != 3 || c.Done != 2 || !slices.Equal(c.Failed, []string{"e2e"}) {
		t.Fatalf("checks=%+v", c)
	}
}

func TestOverviewIncludesMachines(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Hour)
	newer := x.pr(1, "open", time.Minute)
	newer.Title = "Newer"
	x.of.prs[1], x.of.prs[2] = newer, x.pr(2, "open", time.Hour)
	remote := forge.Remote{Host: "github.com", Type: forge.RemoteTypeGitHub, Repo: "Team/Repo"}
	x.m.d.Machines = func(context.Context) ([]Machine, error) {
		return []Machine{{ID: "box", Name: "Box", Platforms: []string{"r-box:opencode"}, AgentName: "Box"}, {ID: "old", Name: "Old", Platforms: []string{"r-old:opencode"}, AgentName: "Old"}, {ID: "off", Name: "Off", Platforms: nil, AgentName: "Off"}}, nil
	}
	x.m.d.SidebarLinks = func(platform string) ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus) {
		if platform != "r-box:opencode" {
			return nil, platforms.PRSidebarUnsupported
		}
		return []platforms.PullRequestSidebarLink{
			{SessionID: "r1", Directory: "/box", Remote: remote, Number: 1, PR: newer, Title: "Remote work", Watching: true},
			{SessionID: "r1", Directory: "/box", Remote: remote, Number: 1, PR: newer},
			{SessionID: "r2", Remote: remote, Number: 2, PR: x.of.prs[2]},
			{SessionID: "r3", Remote: remote, Number: 3, PR: x.pr(3, "merged", 0)},
			{SessionID: "r4", Remote: forge.Remote{Repo: "invalid"}, Number: 4},
		}, platforms.PRSidebarReady
	}
	got := x.read(t, "")
	<-x.done
	if !slices.Equal(got.UnavailableMachines, []string{"Old", "Off"}) || len(got.PullRequests) != 2 {
		t.Fatalf("%+v", got)
	}
	p := got.PullRequests[0]
	if p.PR.Title != "Newer" || len(p.Sessions) != 2 {
		t.Fatalf("one PR on two machines: %+v", p)
	}
	if s := p.Sessions[1]; s.RemoteName != "Box" || s.RemoteID != "box" || s.Title != "Remote work" || !s.Watching || s.Platform != "r-box:opencode" {
		t.Fatalf("remote session: %+v", s)
	}
	x.m.d.Machines = func(context.Context) ([]Machine, error) { return nil, errors.New("database closed") }
	if w := moduletest.Do(moduletest.Mount(x.m), http.MethodGet, "/api/pull-requests", "", ""); w.Code != http.StatusInternalServerError {
		t.Fatalf("unknown machines must not look like a complete list: %d", w.Code)
	}
}

func TestOverviewWithoutForgeAndBatchLimit(t *testing.T) {
	x := newOverviewFixture(t)
	for n := 1; n <= overviewRefreshBatch+1; n++ {
		x.add(t, fmt.Sprintf("s%d", n), n, time.Duration(n)*time.Minute)
	}
	x.settle(t, "")
	if len(x.of.looked) != overviewRefreshBatch || slices.Contains(x.of.looked, overviewRefreshBatch+1) {
		t.Fatalf("most recent PRs first, up to the limit: %v", x.of.looked)
	}
	x.reset()
	x.settle(t, "")
	if !slices.Equal(x.of.looked, []int{overviewRefreshBatch + 1}) {
		t.Fatalf("next run must take the rest: %v", x.of.looked)
	}
	x.m.d.ResolveForge = nil
	if x.read(t, "").Refreshing {
		t.Fatal("refreshing without a forge")
	}
}

func TestOverviewStopsWithTheModule(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Hour)
	x.m.sidebar.workers.Close()
	if x.read(t, "").Refreshing || x.m.overviewState.running {
		t.Fatal("refresh started after shutdown")
	}
}

func TestSidebarSnapshotTitlesUnfinishedPRs(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Hour)
	x.store(t, "s2", 2, func(l *Link) { l.PR.Status = "merged" })
	w := httptest.NewRecorder()
	x.m.sidebarLinksOperation(w, httptest.NewRequest(http.MethodPost, "/", nil), "opencode")
	var rows []platforms.PullRequestSidebarLink
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 2 || rows[0].Title != "Title of s1" || rows[1].Title != "" {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
}

// The PRs pane lists the sessions sharing a finished PR by name, and they can be
// active on different platforms.
func TestSidebarSnapshotTitlesSharedFinishedPRs(t *testing.T) {
	x := newOverviewFixture(t)
	x.m.d.Platform = platformOf("opencode", map[string]string{"elsewhere": "claude"})
	for _, l := range []struct {
		id, status string
		number     int
	}{{"s1", "merged", 1}, {"s2", "merged", 1}, {"s3", "closed", 2}, {"elsewhere", "closed", 2}, {"alone", "merged", 3}} {
		x.store(t, l.id, l.number, func(link *Link) { link.PR.Status = l.status })
	}
	w := httptest.NewRecorder()
	x.m.sidebarLinksOperation(w, httptest.NewRequest(http.MethodPost, "/", nil), "opencode")
	var rows []platforms.PullRequestSidebarLink
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, row := range rows {
		got[row.SessionID] = row.Title
	}
	want := map[string]string{"s1": "Title of s1", "s2": "Title of s2", "s3": "Title of s3", "alone": ""}
	if !maps.Equal(got, want) {
		t.Fatalf("titles=%v, want %v", got, want)
	}
}

// A connected owner can be slow; its titles come from the synced snapshot.
func TestOverviewNeverAsksAnOwnerForTitles(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Hour)
	x.m.d.Platform = platformOf("opencode", map[string]string{"r1": ""})
	x.store(t, "r1", 1, func(l *Link) { l.Platform, l.RemoteID, l.PR = "r-box:opencode", "box", x.of.prs[1] })
	x.m.d.SessionTitle = func(_ context.Context, platform, id string) string {
		if platform != "opencode" {
			t.Errorf("asked %s for the title of %s", platform, id)
		}
		return "Local"
	}
	x.m.d.Machines = func(context.Context) ([]Machine, error) {
		return []Machine{{ID: "box", Name: "Box", Platforms: []string{"r-box:opencode"}, AgentName: "Box"}}, nil
	}
	status, rows := platforms.PRSidebarUnsupported, []platforms.PullRequestSidebarLink(nil)
	x.m.d.SidebarLinks = func(string) ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus) {
		return rows, status
	}
	remote := func() overviewSession {
		t.Helper()
		for _, s := range x.read(t, "").PullRequests[0].Sessions {
			if s.SessionID == "r1" {
				return s
			}
		}
		t.Fatal("legacy row missing")
		return overviewSession{}
	}
	if s := remote(); s.Title != "" || s.RemoteID != "box" {
		t.Fatalf("without a snapshot: %+v", s)
	}
	status = platforms.PRSidebarReady
	rows = []platforms.PullRequestSidebarLink{{SessionID: "r1", Remote: forge.Remote{Host: "github.com", Type: forge.RemoteTypeGitHub, Repo: "team/repo"}, Number: 1, PR: x.of.prs[1], Title: "Synced"}}
	if s := remote(); s.Title != "Synced" || s.RemoteName != "Box" {
		t.Fatalf("with a snapshot: %+v", s)
	}
}

// Running checks come due on every poll and must not starve the PRs that did
// not fit in the first run.
func TestOverviewReadsUncheckedPRsBeforeRunningOnes(t *testing.T) {
	x := newOverviewFixture(t)
	x.of.checks.State = forge.CIStatePending
	last := overviewRefreshBatch + 1
	for n := 1; n <= last; n++ {
		x.add(t, fmt.Sprintf("s%d", n), n, time.Duration(n)*time.Minute)
	}
	x.settle(t, "")
	x.reset()
	x.now = x.now.Add(time.Minute)
	x.settle(t, "")
	if !slices.Contains(x.of.looked, last) || len(x.of.checked) != overviewRefreshBatch {
		t.Fatalf("lookups=%v checks=%d", x.of.looked, len(x.of.checked))
	}
}

func TestOverviewShowsAReopenedPR(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Hour)
	x.store(t, "s1", 1, func(l *Link) { l.PR = x.pr(1, "closed", time.Hour) })
	if _, err := savePRStatus(t.Context(), x.m.d.DB.SQL(), x.only(t), x.pr(1, "open", time.Minute), x.now); err != nil {
		t.Fatal(err)
	}
	if got := x.read(t, ""); len(got.PullRequests) != 1 || got.PullRequests[0].PR.Status != "open" {
		t.Fatalf("reopened PR hidden: %+v", got)
	}
}

func (x *overviewFixture) remoteSnapshot(rows ...platforms.PullRequestSidebarLink) {
	for i := range rows {
		rows[i].Remote = forge.Remote{Host: "github.com", Type: forge.RemoteTypeGitHub, Repo: "team/repo"}
	}
	x.m.d.Machines = func(context.Context) ([]Machine, error) {
		return []Machine{{ID: "box", Name: "Box", Platforms: []string{"r-box:opencode"}, AgentName: "Box"}}, nil
	}
	x.m.d.SidebarLinks = func(string) ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus) {
		return rows, platforms.PRSidebarReady
	}
}

// Every copy of a PR counts before finished ones are dropped.
func TestOverviewReconcilesOwnersBeforeFiltering(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Minute)
	x.remoteSnapshot(
		platforms.PullRequestSidebarLink{SessionID: "r1", Number: 1, PR: x.pr(1, "merged", time.Hour)},
		platforms.PullRequestSidebarLink{SessionID: "r2", Number: 2, PR: x.pr(2, "closed", time.Hour)},
		platforms.PullRequestSidebarLink{SessionID: "r3", Number: 3, PR: x.pr(3, "closed", time.Minute)},
	)
	x.add(t, "s3", 3, time.Hour)
	link := x.only(t)
	link.Number = 2
	if _, err := savePRStatus(t.Context(), x.m.d.DB.SQL(), link, x.pr(2, "open", time.Minute), x.now); err != nil {
		t.Fatal(err)
	}
	got := x.read(t, "").PullRequests
	if len(got) != 1 || got[0].Number != 2 || got[0].PR.Status != "open" || got[0].Sessions[0].SessionID != "r2" {
		t.Fatalf("want only the reopened PR: %+v", got)
	}
}

func TestOverviewMarksReachableSessions(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Hour)
	x.m.d.Platform = platformOf("opencode", map[string]string{"gone": ""})
	x.store(t, "gone", 1, func(l *Link) { l.Platform, l.RemoteID, l.PR = "r-off:opencode", "off", x.of.prs[1] })
	x.remoteSnapshot(platforms.PullRequestSidebarLink{SessionID: "r1", Number: 1, PR: x.of.prs[1]})
	got := map[string]bool{}
	for _, s := range x.read(t, "").PullRequests[0].Sessions {
		got[s.SessionID] = s.Reachable
	}
	if want := map[string]bool{"s1": true, "gone": false, "r1": true}; !maps.Equal(got, want) {
		t.Fatalf("reachable=%v want %v", got, want)
	}
}

// Another worker can learn a host's rate limit after the run was admitted.
func TestOverviewHonorsAPauseLearnedDuringTheRun(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Minute)
	x.add(t, "s2", 2, time.Hour)
	x.of.onLookup = func() {
		x.m.pauseHost("github/github.com", &forgehttp.ResponseError{Status: http.StatusTooManyRequests})
	}
	x.settle(t, "")
	if len(x.of.looked) != 1 || len(x.of.checked) != 0 {
		t.Fatalf("read a paused host: lookups=%v checks=%v", x.of.looked, x.of.checked)
	}
	x.of.onLookup = nil
	x.reset()
	x.now = x.now.Add(3 * time.Minute)
	x.settle(t, "")
	if !slices.Contains(x.of.looked, 2) || len(x.of.checked) != 2 {
		t.Fatalf("skipped reads counted as attempted: lookups=%v checks=%v", x.of.looked, x.of.checked)
	}
}

// The owner's adapter knows a switched conversation only by its execution.
func TestSidebarSnapshotReadsTitlesByExecution(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "root", 1, time.Hour)
	if err := x.m.setRoute(t.Context(), "root", "claude", "execution"); err != nil {
		t.Fatal(err)
	}
	x.m.d.SessionTitle = func(_ context.Context, platform, id string) string { return platform + "/" + id }
	w := httptest.NewRecorder()
	x.m.sidebarLinksOperation(w, httptest.NewRequest(http.MethodPost, "/", nil), "claude")
	var rows []platforms.PullRequestSidebarLink
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Title != "claude/execution" || rows[0].SessionID != "root" {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
}

func TestOverviewHonorsAPauseBeforeTheRequest(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Hour)
	x.pauseBeforeLookup()
	x.settle(t, "")
	if len(x.of.looked) != 0 || len(x.of.checked) != 0 {
		t.Fatalf("read a paused host: lookups=%v checks=%v", x.of.looked, x.of.checked)
	}
	x.now = x.now.Add(3 * time.Minute)
	x.settle(t, "")
	if len(x.of.looked) != 1 || len(x.of.checked) != 1 {
		t.Fatalf("skipped read counted as attempted: lookups=%v checks=%v", x.of.looked, x.of.checked)
	}
}

// scriptedLookups answers lookups in call order.
type scriptedLookups struct {
	*overviewForge
	calls   atomic.Int32
	lookups []func() forge.PR
}

func (f *scriptedLookups) LookupPR(context.Context, string, int) (forge.PR, error) {
	return f.lookups[f.calls.Add(1)-1](), nil
}

// The overview starts first but reads the PR last, after it was reopened, while
// the periodic worker read it closed. Neither can write the cache in time, and
// the worker saves first. The overview's later reading must still win.
func TestOverlappingRefreshesKeepTheLatestReading(t *testing.T) {
	x := newOverviewFixture(t)
	x.add(t, "s1", 1, time.Hour)
	link := x.only(t)
	var ticks atomic.Int64
	start := x.now
	x.m.d.Now = func() time.Time { return start.Add(time.Duration(ticks.Add(1)) * time.Millisecond) }
	// busy keeps the only writer past the lookup's cache write deadline.
	busy := func() {
		tx, err := x.m.d.DB.SQL().BeginTx(t.Context(), nil)
		if err == nil {
			_, err = tx.Exec(`DELETE FROM pr_conversation_route`)
		}
		if err != nil {
			t.Error(err)
			return
		}
		time.AfterFunc(3*prStatusWriteTimeout, func() { _ = tx.Rollback() })
	}
	overviewWaits, workerRead, workerDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	f := &scriptedLookups{overviewForge: x.of}
	f.lookups = []func() forge.PR{
		func() forge.PR { busy(); close(workerRead); return x.pr(1, "closed", time.Hour) },
		func() forge.PR { <-workerDone; busy(); return x.pr(1, "open", time.Hour) },
	}
	var resolved atomic.Int32
	x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) {
		if resolved.Add(1) == 2 { // the overview's lookup, just before its request
			close(overviewWaits)
			<-workerRead
		}
		return f, true
	}
	var overview sync.WaitGroup
	overview.Go(func() {
		p := &overviewPR{Remote: link.Remote, Number: 1, PR: link.PR, key: prStatusURL(link), local: []Link{link}}
		x.m.refreshOverviewHost(t.Context(), []*overviewPR{p}, false)
	})
	<-overviewWaits
	x.m.refreshStatuses(t.Context())
	if got := x.saved(t, "s1").Status; got != "closed" {
		t.Errorf("the worker was meant to save first: %q", got)
	}
	close(workerDone)
	overview.Wait()
	if got := x.saved(t, "s1").Status; got != "open" {
		t.Fatalf("reopened PR saved as %q", got)
	}
	if entry, ok := x.m.cachedPRStatus(t.Context(), link); !ok || entry.pr.Status != "open" {
		t.Fatalf("cached: %+v", entry)
	}
}

func TestObservationTimesAreStrictlyOrdered(t *testing.T) {
	x := newOverviewFixture(t)
	first, second := x.m.observationTime(), x.m.observationTime()
	if second.UnixMilli() <= first.UnixMilli() {
		t.Fatalf("%v then %v", first, second)
	}
}
