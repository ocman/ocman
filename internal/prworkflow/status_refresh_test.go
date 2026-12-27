package prworkflow

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
	"github.com/ocman/ocman/internal/platforms"
)

// refreshForge answers each PR number separately and records lookups in order.
type refreshForge struct {
	*fakeForge
	prs     map[int]forge.PR
	errs    map[int]error
	looked  []int
	onFetch func(number int)
}

func (f *refreshForge) LookupPR(_ context.Context, _ string, number int) (forge.PR, error) {
	f.looked = append(f.looked, number)
	if f.onFetch != nil {
		f.onFetch(number)
	}
	return f.prs[number], f.errs[number]
}

type refreshFixture struct {
	*fixture
	forge   *refreshForge
	now     time.Time
	changed []string
}

func newRefreshFixture(t *testing.T) *refreshFixture {
	t.Helper()
	x := &refreshFixture{fixture: ownerFixture(t), now: time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)}
	x.forge = &refreshForge{fakeForge: x.f, prs: map[int]forge.PR{}, errs: map[int]error{}}
	x.m.d.Now = func() time.Time { return x.now }
	x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return x.forge, true }
	x.m.d.Changed = func(_, sessionID string) { x.changed = append(x.changed, sessionID) }
	return x
}

func refreshPR(number int, status string) forge.PR {
	return forge.PR{Number: number, Title: "Title", Body: "Description", Status: status, URL: fmt.Sprintf("https://github.com/team/repo/pull/%d", number)}
}

// store saves a link whose PR was open when it was linked.
func (x *refreshFixture) store(t *testing.T, session string, number int, edit ...func(*Link)) {
	t.Helper()
	l := Link{Platform: "opencode", SessionID: session, Directory: "/repo", RemoteID: "local", Number: number, PR: refreshPR(number, "open"),
		Remote: forge.Remote{Name: "origin", Host: "github.com", Type: forge.RemoteTypeGitHub, Repo: "team/repo"}}
	for _, e := range edit {
		e(&l)
	}
	if err := x.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	x.changed = nil
}

func (x *refreshFixture) saved(t *testing.T, session string) forge.PR {
	t.Helper()
	links, err := x.m.links(t.Context(), session)
	if err != nil || len(links) != 1 {
		t.Fatalf("links=%+v err=%v", links, err)
	}
	return links[0].PR
}

func TestStatusRefreshSavesUnwatchedMerges(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "s1", 1)
	x.store(t, "s2", 1)
	x.store(t, "s3", 2, func(l *Link) { l.PR.UpdatedAt = x.now })
	x.forge.prs[1], x.forge.prs[2] = refreshPR(1, "merged"), refreshPR(2, "open")
	// The same instant in another zone is not a change.
	same := x.forge.prs[2]
	same.UpdatedAt = x.now.In(time.FixedZone("CET", 3600))
	x.forge.prs[2] = same

	x.m.refreshStatuses(t.Context())
	for session, want := range map[string]string{"s1": "merged", "s2": "merged", "s3": "open"} {
		if got := x.saved(t, session).Status; got != want {
			t.Errorf("%s status=%q want %q", session, got, want)
		}
	}
	if len(x.forge.looked) != 2 {
		t.Fatalf("one lookup per PR expected: %v", x.forge.looked)
	}
	if len(x.changed) != 2 {
		t.Fatalf("only changed sessions are announced: %v", x.changed)
	}

	// Merged is final; an open PR is reread only once its status has aged.
	x.forge.looked = nil
	x.now = x.now.Add(statusRefreshAge - time.Second)
	x.m.refreshStatuses(t.Context())
	if len(x.forge.looked) != 0 {
		t.Fatalf("reread too early: %v", x.forge.looked)
	}
	x.now = x.now.Add(2 * time.Second)
	x.m.refreshStatuses(t.Context())
	if len(x.forge.looked) != 1 || x.forge.looked[0] != 2 {
		t.Fatalf("aged open PR not reread: %v", x.forge.looked)
	}
}

func TestStatusRefreshReusesObservedStatusAndKeepsDescription(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "s1", 1)
	x.forge.prs[1] = refreshPR(1, "merged")
	links, err := x.m.links(t.Context(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	// A sidebar read saw the merge but never saved it with the link.
	if _, err := x.m.lookupPRMetadata(t.Context(), links[0], true); err != nil {
		t.Fatal(err)
	}
	x.forge.looked = nil
	x.m.refreshStatuses(t.Context())
	if got := x.saved(t, "s1"); got.Status != "merged" || got.Body != "Description" || len(x.forge.looked) != 0 {
		t.Fatalf("saved=%+v lookups=%v", got, x.forge.looked)
	}
}

func TestStatusRefreshIsBoundedAndReachesEveryPR(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	total := statusRefreshBatch + 5
	for n := 1; n <= total; n++ {
		x.store(t, fmt.Sprintf("s%d", n), n)
		x.forge.prs[n] = refreshPR(n, "open")
	}
	x.m.refreshStatuses(t.Context())
	if len(x.forge.looked) != statusRefreshBatch {
		t.Fatalf("lookups=%d want %d", len(x.forge.looked), statusRefreshBatch)
	}
	x.m.refreshStatuses(t.Context())
	seen := map[int]bool{}
	for _, n := range x.forge.looked {
		seen[n] = true
	}
	if len(seen) != total || len(x.forge.looked) != total {
		t.Fatalf("saw %d PRs in %d lookups, want %d", len(seen), len(x.forge.looked), total)
	}
}

func TestStatusRefreshSkipsWatchedClosedAndRemoteLinks(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "watched", 1, func(l *Link) { l.Watching = true })
	x.store(t, "closed", 2, func(l *Link) { l.PR.Status = "closed" })
	x.store(t, "legacy", 3, func(l *Link) { l.Platform, l.RemoteID = "r-box:opencode", "box" })
	x.store(t, "offline", 4, func(l *Link) { l.Platform, l.RemoteID = "r-gone:opencode", "gone" })
	x.m.d.Remote = func(target Target) (platforms.PullRequestWorkflow, error) {
		switch target.RemoteID {
		case "box":
			return &workflowBridge{}, nil
		case "gone":
			return nil, errors.New("disconnected")
		}
		return nil, nil
	}
	x.m.refreshStatuses(t.Context())
	if len(x.forge.looked) != 0 || len(x.changed) != 0 {
		t.Fatalf("lookups=%v changed=%v", x.forge.looked, x.changed)
	}
}

func TestStatusRefreshFailures(t *testing.T) {
	t.Parallel()
	limited := &forgehttp.ResponseError{Status: http.StatusTooManyRequests}
	limited.RateLimit = forge.RateLimit{Limited: true, ResetAt: time.Date(2026, 12, 27, 13, 0, 0, 0, time.UTC)}
	for _, tc := range []struct {
		name string
		err  error
		// first and second count lookups in the first two runs of three PRs
		// whose first lookup fails.
		first, second int
	}{
		{"missing PR does not block others", &forgehttp.ResponseError{Status: http.StatusNotFound}, 3, 0},
		{"unreachable host waits for the next run", errors.New("timeout"), 1, 2},
		{"rate limit pauses the host", limited, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			x := newRefreshFixture(t)
			for n := 1; n <= 3; n++ {
				x.store(t, fmt.Sprintf("s%d", n), n)
				x.forge.prs[n] = refreshPR(n, "open")
			}
			x.forge.errs[1] = tc.err
			for run, want := range []int{tc.first, tc.second} {
				x.forge.looked = nil
				x.m.refreshStatuses(t.Context())
				if len(x.forge.looked) != want {
					t.Fatalf("run %d: lookups=%v want %d", run+1, x.forge.looked, want)
				}
			}
			if got := x.saved(t, "s1").Status; got != "open" {
				t.Fatalf("failed lookup changed the status to %q", got)
			}
			x.now = x.now.Add(2 * time.Hour)
			x.forge.looked, x.forge.errs = nil, nil
			x.m.refreshStatuses(t.Context())
			if len(x.forge.looked) != 3 {
				t.Fatalf("not retried after the delay: %v", x.forge.looked)
			}
		})
	}
}

func TestStatusRefreshNeedsAWorkingForge(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "s1", 1)
	// Anonymous reads would use up the small quota the dashboard shares.
	x.f.userErr = forge.ErrUnauthenticated
	x.m.refreshStatuses(t.Context())
	x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return nil, false }
	x.m.refreshStatuses(t.Context())
	x.m.d.ResolveForge = nil
	x.m.refreshStatuses(t.Context())
	if len(x.forge.looked) != 0 {
		t.Fatalf("lookups=%v", x.forge.looked)
	}
}

func TestStatusRefreshKeepsChangesMadeDuringTheLookup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		edit  func(*Link)
		check func(Link) bool
	}{
		{"watch started", func(l *Link) { l.Watching = true }, func(l Link) bool { return l.Watching && l.PR.Title == "Title" }},
		{"merge confirmed", func(l *Link) { l.PR.Status = "merged" }, func(l Link) bool { return l.PR.Status == "merged" }},
		{"newer status saved", func(l *Link) { l.PR.UpdatedAt = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC) }, func(l Link) bool { return l.PR.Title == "Title" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			x := newRefreshFixture(t)
			x.store(t, "s1", 1)
			late := refreshPR(1, "open")
			late.Title = "Late"
			x.forge.prs[1] = late
			x.forge.onFetch = func(int) { x.store(t, "s1", 1, tc.edit) }
			x.m.refreshStatuses(t.Context())
			if l := x.only(t); !tc.check(l) {
				t.Fatalf("lost the newer change: %+v", l)
			}
		})
	}
	t.Run("unlinked", func(t *testing.T) {
		x := newRefreshFixture(t)
		x.store(t, "s1", 1)
		x.forge.prs[1] = refreshPR(1, "merged")
		x.forge.onFetch = func(int) {
			links, _ := x.m.links(t.Context(), "s1")
			if err := x.m.remove(t.Context(), links[0]); err != nil {
				t.Error(err)
			}
		}
		x.m.refreshStatuses(t.Context())
		if links, err := x.m.links(t.Context(), "s1"); err != nil || len(links) != 0 {
			t.Fatalf("unlinked PR came back: %v %v", links, err)
		}
	})
}

func TestStatusRefreshStopsWithItsWorker(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "s1", 1)
	x.store(t, "s2", 2)
	ctx, cancel := context.WithCancel(t.Context())
	x.forge.errs[1], x.forge.errs[2] = context.Canceled, context.Canceled
	x.forge.onFetch = func(int) { cancel() }
	x.m.refreshStatuses(ctx)
	if len(x.forge.looked) != 1 || len(x.m.statusRetry) != 0 {
		t.Fatalf("lookups=%v retries=%v", x.forge.looked, x.m.statusRetry)
	}
}

func TestRunRefreshesUnwatchedStatuses(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "s1", 1)
	x.forge.prs[1] = refreshPR(1, "merged")
	changed := make(chan struct{}, 1)
	x.m.d.Changed = func(string, string) { changed <- struct{}{} }
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); x.m.Run(ctx) }()
	select {
	case <-changed:
	case <-time.After(10 * time.Second):
		t.Error("Run never refreshed the saved status")
	}
	cancel()
	<-done
	if got := x.saved(t, "s1").Status; got != "merged" {
		t.Fatalf("status=%q", got)
	}
}

// A PR reopened during the lookup must not be saved as closed: closed PRs are
// never reread, so the row would stay wrong.
func TestStatusRefreshDropsASupersededObservation(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "s1", 1)
	x.forge.prs[1] = refreshPR(1, "closed")
	reopened := refreshPR(1, "open")
	reopened.Title = "Reopened"
	link := x.only(t)
	x.forge.onFetch = func(int) {
		if saved, err := savePRStatus(t.Context(), x.m.d.DB.SQL(), link, reopened, x.now.Add(time.Second)); err != nil || !saved {
			t.Errorf("saved=%v err=%v", saved, err)
		}
	}
	x.m.refreshStatuses(t.Context())
	if got := x.saved(t, "s1"); got.Status != "open" {
		t.Fatalf("superseded response saved: %+v", got)
	}
	x.forge.looked = nil
	x.now = x.now.Add(statusRefreshInterval)
	x.m.refreshStatuses(t.Context())
	if got := x.saved(t, "s1"); got.Title != "Reopened" || len(x.forge.looked) != 0 {
		t.Fatalf("winning observation not saved: %+v lookups=%v", got, x.forge.looked)
	}
}

// A busy writer can make the lookup skip its cache write. The older cache row
// must not veto the newer status.
func TestStatusRefreshSavesDespiteASkippedCacheWrite(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "s1", 1)
	if _, err := savePRStatus(t.Context(), x.m.d.DB.SQL(), x.only(t), refreshPR(1, "open"), x.now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	x.forge.prs[1] = refreshPR(1, "closed")
	x.forge.onFetch = func(int) {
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
	x.m.refreshStatuses(t.Context())
	if got := x.saved(t, "s1").Status; got != "closed" {
		t.Fatalf("status=%q", got)
	}
}

func TestStatusRefreshSavesACachedMergeDuringBackoff(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "s1", 1)
	x.forge.errs[1] = errors.New("timeout")
	x.m.refreshStatuses(t.Context())
	if _, err := savePRStatus(t.Context(), x.m.d.DB.SQL(), x.only(t), refreshPR(1, "merged"), x.now); err != nil {
		t.Fatal(err)
	}
	x.forge.looked = nil
	x.now = x.now.Add(statusRefreshInterval)
	x.m.refreshStatuses(t.Context())
	if got := x.saved(t, "s1").Status; got != "merged" || len(x.forge.looked) != 0 {
		t.Fatalf("status=%q lookups=%v", got, x.forge.looked)
	}
}

// Not parallel: it reads the global logger.
func TestStatusRefreshLogsStorageFailures(t *testing.T) {
	x := newRefreshFixture(t)
	x.store(t, "s1", 1)
	link := x.only(t)
	hook := logtest.NewGlobal()
	defer hook.Reset()
	warnings := func() (n int) {
		for _, e := range hook.AllEntries() {
			if e.Message == "save refreshed PR status" || e.Message == "read linked PRs for status refresh" {
				n++
			}
		}
		hook.Reset()
		return n
	}
	merged := refreshPR(1, "merged")
	if _, err := x.m.d.DB.SQL().Exec(`CREATE TRIGGER fail_update BEFORE UPDATE ON session_pull_request BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	x.m.saveStatus(t.Context(), []Link{link}, merged, x.now)
	if n := warnings(); n != 1 {
		t.Fatalf("failed write logged %d times", n)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	x.m.saveStatus(cancelled, []Link{link}, merged, x.now)
	x.m.refreshStatuses(cancelled)
	if err := x.m.remove(t.Context(), link); err != nil {
		t.Fatal(err)
	}
	x.m.saveStatus(t.Context(), []Link{link}, merged, x.now)
	if n := warnings(); n != 0 {
		t.Fatalf("cancellation or unlinking logged %d times", n)
	}
	if _, err := x.m.d.DB.SQL().Exec(`DROP TABLE session_pull_request`); err != nil {
		t.Fatal(err)
	}
	x.m.refreshStatuses(t.Context())
	x.m.saveStatus(t.Context(), []Link{link}, merged, x.now)
	if n := warnings(); n != 2 {
		t.Fatalf("failed reads logged %d times", n)
	}
}

// Two workers can read one PR while neither can write the cache. The later
// observation must win whichever is saved last, also when it changes nothing.
func TestStatusRefreshSavesInObservationOrder(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "s1", 1)
	link := x.only(t)
	if _, err := savePRStatus(t.Context(), x.m.d.DB.SQL(), link, refreshPR(1, "draft"), x.now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	x.m.saveStatus(t.Context(), []Link{link}, refreshPR(1, "open"), x.now.Add(time.Second))
	x.m.saveStatus(t.Context(), []Link{link}, refreshPR(1, "closed"), x.now)
	if got := x.saved(t, "s1").Status; got != "open" {
		t.Fatalf("late older observation saved: %q", got)
	}
}

// pauseBeforeLookup records a rate limit after a run admitted the PR but before
// its request is sent, where resolving the forge is the last step.
func (x *refreshFixture) pauseBeforeLookup() {
	resolve, calls := x.m.d.ResolveForge, 0
	x.m.d.ResolveForge = func(r forge.Remote) (forge.Forge, bool) {
		if calls++; calls == 2 {
			x.m.pauseHost("github/github.com", &forgehttp.ResponseError{Status: http.StatusTooManyRequests})
		}
		return resolve(r)
	}
}

func TestStatusRefreshHonorsAPauseBeforeTheRequest(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "s1", 1)
	x.forge.prs[1] = refreshPR(1, "merged")
	x.pauseBeforeLookup()
	x.m.refreshStatuses(t.Context())
	if len(x.forge.looked) != 0 || len(x.m.statusRetry) != 0 {
		t.Fatalf("lookups=%v retries=%v", x.forge.looked, x.m.statusRetry)
	}
	x.now = x.now.Add(3 * time.Minute)
	x.m.refreshStatuses(t.Context())
	if got := x.saved(t, "s1").Status; got != "merged" {
		t.Fatalf("not read after the pause: %q", got)
	}
}
