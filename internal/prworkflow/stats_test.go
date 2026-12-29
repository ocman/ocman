package prworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
)

func sizedPR(number int, status string, created time.Time, added, removed int) forge.PR {
	pr := refreshPR(number, status)
	pr.CreatedAt, pr.Additions, pr.Deletions = created, &added, &removed
	return pr
}

func (x *refreshFixture) stats(t *testing.T, query string) prStats {
	t.Helper()
	w := moduletest.Do(moduletest.Mount(x.m), http.MethodGet, "/api/analytics/pull-requests"+query, "", "")
	var result prStats
	if err := json.Unmarshal(w.Body.Bytes(), &result); w.Code != http.StatusOK || err != nil {
		t.Fatalf("%d %s %v", w.Code, w.Body, err)
	}
	return result
}

func TestStatsCountsEachLinkedPROnItsCreationDay(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	day := func(d int) time.Time { return time.Date(2026, 12, d, 12, 0, 0, 0, time.Local) }
	link := func(session string, pr forge.PR, dir string) {
		x.store(t, session, pr.Number, func(l *Link) { l.PR, l.Directory = pr, dir })
	}
	link("s1", sizedPR(1, "merged", day(24), 10, 4), "/repo")
	link("s2", refreshPR(1, "merged"), "/repo/sub") // an older copy of the same PR
	link("s3", sizedPR(2, "open", day(24), 5, 0), "/repo-other")
	link("s4", sizedPR(3, "draft", day(26), 1, 1), "/repo")
	link("s5", sizedPR(4, "closed", day(26), 2, 2), "/repo")
	link("s6", refreshPR(5, "merged"), "/repo") // never dated
	unsized := refreshPR(6, "merged")
	unsized.CreatedAt = day(26)
	link("s7", unsized, "/repo")

	all := x.stats(t, "")
	want := []statsDay{
		{Date: "2026-12-24", Open: 1, Merged: 1, Additions: 15, Deletions: 4},
		{Date: "2026-12-25"},
		{Date: "2026-12-26", Draft: 1, Closed: 1, Merged: 1, Additions: 3, Deletions: 3},
	}
	if len(all.Daily) < 3 || fmt.Sprint(all.Daily[:3]) != fmt.Sprint(want) || all.Undated != 1 || all.Unsized != 1 {
		t.Fatalf("stats=%+v", all)
	}
	if last := all.Daily[len(all.Daily)-1].Date; last != x.now.In(time.Local).Format(time.DateOnly) {
		t.Fatalf("all time ends at %s", last)
	}
	// A sibling directory sharing the prefix is out of scope.
	scoped := x.stats(t, "?from=2026-12-24&to=2026-12-24&dir=%2Frepo%2F")
	if len(scoped.Daily) != 1 || scoped.Daily[0].Merged != 1 || scoped.Daily[0].Open != 0 {
		t.Fatalf("scoped=%+v", scoped)
	}
	// An empty range keeps its days, and a future end stops at today.
	if empty := x.stats(t, "?from=2026-12-01&to=2026-12-03"); len(empty.Daily) != 3 {
		t.Fatalf("empty=%+v", empty)
	}
	if future := x.stats(t, "?from=2026-12-26&to=9999-01-01"); len(future.Daily) > 3 {
		t.Fatalf("future=%+v", future)
	}
}

func TestStatsWithoutLinks(t *testing.T) {
	t.Parallel()
	if got := newRefreshFixture(t).stats(t, "?days=0"); got.Daily == nil || len(got.Daily) != 0 {
		t.Fatalf("stats=%+v", got)
	}
}

func TestStatsWindowRejectsInvalidRanges(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	for _, query := range []string{"from=2026-12-01", "to=2026-12-01", "from=2026-12-02&to=2026-12-01", "from=0001-01-01&to=2026-12-01", "from=x&to=y"} {
		if w := moduletest.Do(moduletest.Mount(x.m), http.MethodGet, "/api/analytics/pull-requests?"+query, "", ""); w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", query, w.Code)
		}
	}
	if _, err := parseStatsWindow(url.Values{}, x.now); err != nil {
		t.Fatal(err)
	}
}

func TestStatsIncludesRemoteMachines(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	created := x.now.Add(-24 * time.Hour)
	x.store(t, "s1", 1)
	x.m.d.Machines = func(context.Context) ([]Machine, error) {
		return []Machine{{ID: "box", Name: "box", Platforms: []string{"r-box:opencode"}}, {ID: "off", Name: "off"}}, nil
	}
	x.m.d.SidebarLinks = func(string) ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus) {
		remote := forge.Remote{Host: "github.com", Type: forge.RemoteTypeGitHub, Repo: "team/repo"}
		return []platforms.PullRequestSidebarLink{
			{SessionID: "r1", Directory: "/far", Remote: remote, Number: 1, PR: sizedPR(1, "merged", created, 7, 3)},
			{SessionID: "r1", Directory: "/far", Remote: remote, Number: 2, PR: sizedPR(2, "open", created, 1, 1)},
		}, platforms.PRSidebarReady
	}
	got := x.stats(t, "")
	if len(got.Daily) != 2 || got.Daily[0].Merged != 1 || got.Daily[0].Open != 1 || got.Daily[0].Additions != 8 || got.Undated != 0 || got.UnavailableMachines != 1 {
		t.Fatalf("stats=%+v", got)
	}
	x.m.d.Machines = func(context.Context) ([]Machine, error) { return nil, errors.New("broken") }
	if w := moduletest.Do(moduletest.Mount(x.m), http.MethodGet, "/api/analytics/pull-requests", "", ""); w.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d", w.Code)
	}
}

func TestBackfillStatsReadsFinishedPRsOnce(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	created := x.now.Add(-48 * time.Hour)
	merged := func(l *Link) { l.PR.Status = "merged" }
	x.store(t, "s1", 1, merged)
	x.store(t, "s2", 1, merged)
	x.store(t, "s3", 2, func(l *Link) { l.PR = sizedPR(2, "closed", created, 1, 1) })
	x.store(t, "s4", 3, func(l *Link) { l.PR.Status, l.Watching = "open", true })
	x.forge.prs[1] = sizedPR(1, "merged", created, 12, 0)
	// The status belongs to the watch, which still has to notice the change.
	x.forge.prs[3] = sizedPR(3, "closed", created, 3, 4)

	x.m.refreshSaved(t.Context())
	if len(x.forge.looked) != 2 {
		t.Fatalf("one read per PR without stats expected: %v", x.forge.looked)
	}
	for _, session := range []string{"s1", "s2"} {
		pr := x.saved(t, session)
		if missingStats(pr) || !pr.CreatedAt.Equal(created) || *pr.Additions != 12 || *pr.Deletions != 0 || pr.Title != "Title" || pr.Status != "merged" {
			t.Errorf("%s=%+v", session, pr)
		}
	}
	links, err := x.m.links(t.Context(), "s4")
	if err != nil || !links[0].Watching || links[0].PR.Status != "open" || *links[0].PR.Deletions != 4 {
		t.Fatalf("watched=%+v err=%v", links, err)
	}
	x.m.refreshSaved(t.Context())
	if len(x.forge.looked) != 2 {
		t.Fatalf("reread: %v", x.forge.looked)
	}
}

func TestBackfillStatsBacksOff(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	merged := func(l *Link) { l.PR.Status = "merged" }
	x.store(t, "s1", 1, merged)
	x.store(t, "s2", 2, merged)
	x.forge.prs[1] = refreshPR(1, "merged") // the forge reports no stats
	x.forge.errs[2] = errors.New("boom")
	x.m.backfillStats(t.Context())
	x.m.backfillStats(t.Context())
	if len(x.forge.looked) != 2 {
		t.Fatalf("retried at once: %v", x.forge.looked)
	}
	x.now = x.now.Add(statusRetryMax)
	x.m.backfillStats(t.Context())
	if len(x.forge.looked) != 4 {
		t.Fatalf("never retried: %v", x.forge.looked)
	}
}

func TestBackfillStatsIsBatchedAndHonorsPauses(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	for n := 1; n <= statusRefreshBatch+5; n++ {
		x.store(t, "s1", n, func(l *Link) { l.PR.Status = "merged" })
		x.forge.prs[n] = sizedPR(n, "merged", x.now, 1, 1)
	}
	x.m.backfillStats(t.Context())
	if len(x.forge.looked) != statusRefreshBatch {
		t.Fatalf("looked=%d", len(x.forge.looked))
	}
	x.forge.looked = nil
	x.forge.errs[statusRefreshBatch+1] = forge.ErrRateLimited
	for n := statusRefreshBatch + 2; n <= statusRefreshBatch+5; n++ {
		x.forge.errs[n] = forge.ErrRateLimited
	}
	x.m.backfillStats(t.Context())
	x.m.backfillStats(t.Context())
	if len(x.forge.looked) != 1 {
		t.Fatalf("read a rate-limited host again: %v", x.forge.looked)
	}
	x.m.d.ResolveForge = nil
	x.m.backfillStats(t.Context())
}

func TestStatsCountsReopenedPRAsOpen(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	created := x.now.Add(-24 * time.Hour)
	closed := sizedPR(1, "closed", created, 1, 1)
	closed.UpdatedAt = x.now.Add(-time.Hour)
	x.store(t, "s1", 1, func(l *Link) { l.PR = closed })
	links, err := x.m.links(t.Context(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	// A sidebar read caches the reopened PR but leaves the saved link closed.
	reopened := closed
	reopened.Status, reopened.UpdatedAt = "open", x.now
	x.forge.prs[1] = reopened
	if _, err := x.m.lookupPRMetadata(t.Context(), links[0], true); err != nil {
		t.Fatal(err)
	}
	if got := x.stats(t, "").Daily[0]; got.Open != 1 || got.Closed != 0 {
		t.Fatalf("day=%+v", got)
	}
}

func TestBackfillStatsKeepsStoredValuesTheForgeOmits(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	created := x.now.Add(-24 * time.Hour)
	x.store(t, "s1", 1, func(l *Link) { l.PR.Status, l.PR.CreatedAt = "merged", created })
	added := 0
	partial := refreshPR(1, "merged")
	partial.Additions = &added
	x.forge.prs[1] = partial
	x.m.backfillStats(t.Context())
	pr := x.saved(t, "s1")
	if !pr.CreatedAt.Equal(created) || pr.Additions == nil || *pr.Additions != 0 || pr.Deletions != nil {
		t.Fatalf("pr=%+v", pr)
	}
}

func TestStatsCountsWorktreeSessionsTowardTheirProject(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	created := x.now.Add(-24 * time.Hour)
	for i, dir := range []string{"/src/.worktrees/repo/session-1", "/src/.worktrees/repo-other/session-2"} {
		x.store(t, fmt.Sprintf("s%d", i), i+1, func(l *Link) { l.PR, l.Directory = sizedPR(i+1, "merged", created, 1, 1), dir })
	}
	for dir, want := range map[string]int{"/src/repo": 1, "/src": 2, "/src/.worktrees/repo/session-1": 1, "/src/rep": 0} {
		got := 0
		for _, day := range x.stats(t, "?dir="+url.QueryEscape(dir)).Daily {
			got += day.Merged
		}
		if got != want {
			t.Errorf("%s: merged=%d want %d", dir, got, want)
		}
	}
}

func TestBackfillStatsSavesAMergeItSees(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	// Closed when last seen, then reopened and merged without being observed.
	x.store(t, "s1", 1, func(l *Link) { l.PR.Status = "closed" })
	x.store(t, "s2", 1, func(l *Link) { l.Watching = true })
	x.forge.prs[1] = sizedPR(1, "merged", x.now.Add(-24*time.Hour), 2, 3)
	x.m.backfillStats(t.Context())
	if pr := x.saved(t, "s1"); pr.Status != "merged" || missingStats(pr) {
		t.Fatalf("pr=%+v", pr)
	}
	// A watch still has to report the merge itself.
	if pr := x.saved(t, "s2"); pr.Status != "open" || missingStats(pr) {
		t.Fatalf("watched=%+v", pr)
	}
}

func (x *refreshFixture) sessionsCreated(created map[string]time.Time) {
	x.m.d.SessionsCreated = func(context.Context, []string) (map[string]time.Time, error) { return created, nil }
}

func TestStatsCountsAnOldPROnTheDayItsSessionStarted(t *testing.T) {
	t.Parallel()
	day := func(d int) time.Time { return time.Date(2026, 12, d, 12, 0, 0, 0, time.Local) }
	for name, tc := range map[string]struct {
		sessions map[string]time.Time // of s1 and s2, both linked to the PR
		want     string
	}{
		"session after the PR":   {map[string]time.Time{"s1": day(20), "s2": day(20)}, "2026-12-20"},
		"session before the PR":  {map[string]time.Time{"s1": day(1), "s2": day(20)}, "2026-12-10"},
		"earliest session":       {map[string]time.Time{"s1": day(22), "s2": day(15)}, "2026-12-15"},
		"one session is unknown": {map[string]time.Time{"s2": day(15)}, "2026-12-15"},
		"no session is known":    {nil, "2026-12-10"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newRefreshFixture(t)
			x.sessionsCreated(tc.sessions)
			for _, session := range []string{"s1", "s2"} {
				x.store(t, session, 1, func(l *Link) { l.PR = sizedPR(1, "merged", day(10), 1, 1) })
			}
			got := x.stats(t, "")
			if len(got.Daily) == 0 || got.Daily[0].Date != tc.want || got.Daily[0].Merged != 1 {
				t.Fatalf("stats=%+v want %s", got, tc.want)
			}
		})
	}
}

func TestStatsUsesSessionDatesFromRemoteOwners(t *testing.T) {
	t.Parallel()
	owner := newRefreshFixture(t)
	started := owner.now.Add(-24 * time.Hour)
	owner.sessionsCreated(map[string]time.Time{"s1": started})
	owner.store(t, "s1", 1, func(l *Link) { l.PR = sizedPR(1, "merged", owner.now.Add(-240*time.Hour), 1, 1) })
	w := httptest.NewRecorder()
	owner.m.sidebarLinksOperation(w, httptest.NewRequest(http.MethodPost, "/", nil), "opencode")
	var rows []platforms.PullRequestSidebarLink
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("%s %v", w.Body, err)
	}

	hub := newRefreshFixture(t)
	hub.m.d.Machines = func(context.Context) ([]Machine, error) {
		return []Machine{{ID: "box", Name: "box", Platforms: []string{"r-box:opencode"}}}, nil
	}
	hub.m.d.SidebarLinks = func(string) ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus) {
		return rows, platforms.PRSidebarReady
	}
	got := hub.stats(t, "")
	if want := started.In(time.Local).Format(time.DateOnly); len(got.Daily) == 0 || got.Daily[0].Date != want || got.Daily[0].Merged != 1 {
		t.Fatalf("stats=%+v want %s", got, want)
	}
}

func TestUnreadableSessionDatesAreReported(t *testing.T) {
	t.Parallel()
	x := newRefreshFixture(t)
	x.store(t, "s1", 1)
	x.m.d.SessionsCreated = func(context.Context, []string) (map[string]time.Time, error) { return nil, errors.New("broken") }
	if w := moduletest.Do(moduletest.Mount(x.m), http.MethodGet, "/api/analytics/pull-requests", "", ""); w.Code != http.StatusInternalServerError {
		t.Errorf("stats status=%d", w.Code)
	}
	w := httptest.NewRecorder()
	x.m.sidebarLinksOperation(w, httptest.NewRequest(http.MethodPost, "/", nil), "opencode")
	if w.Code != http.StatusInternalServerError {
		t.Errorf("sidebar status=%d", w.Code)
	}
}
