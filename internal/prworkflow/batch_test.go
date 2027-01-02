package prworkflow

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/testutil"
)

func savedLink(session string, number int) Link {
	return Link{SessionID: session, RemoteID: "local", Number: number, Remote: forge.Remote{Host: "github.com", Repo: "team/repo"}, PR: forge.PR{Status: "open"}}
}

// A batch resolves each link as currentPlatform does: a stored route wins, then
// what the conversation resolves to, then a remote session's saved route.
func TestCurrentPlatformsMatchesCurrentPlatform(t *testing.T) {
	x := ownerFixture(t)
	x.m.d.Platform = platformOf("opencode", map[string]string{"unserved": "", "legacy": "", "switched": "cnx_other"})
	for _, id := range []string{"routed", "switched-routed"} {
		if err := x.m.setRoute(t.Context(), id, "codex", "exec-"+id); err != nil {
			t.Fatal(err)
		}
	}
	var links []Link
	for i, id := range []string{"plain", "routed", "switched", "switched-routed", "unserved", "legacy", "plain"} {
		l := savedLink(id, i)
		if id == "legacy" || id == "routed" {
			l.Platform = "r-box:opencode"
		}
		links = append(links, l)
	}
	var want []string
	for _, l := range links {
		platform, err := x.m.currentPlatform(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, platform)
	}
	if expected := []string{"opencode", "codex", "cnx_other", "codex", "", "r-box:opencode", "opencode"}; !slices.Equal(want, expected) {
		t.Fatalf("single = %q, want %q", want, expected)
	}
	check := func(name string) {
		t.Helper()
		if got, err := x.m.currentPlatforms(t.Context(), links); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: batch = %q, %v; single = %q", name, got, err, want)
		}
	}
	check("one by one")
	var asked [][]string
	x.m.d.Platforms = func(ctx context.Context, ids []string) (map[string]string, error) {
		asked = append(asked, slices.Sorted(slices.Values(ids)))
		out := map[string]string{}
		for _, id := range ids {
			if platform, err := x.m.d.Platform(ctx, id); err != nil {
				return nil, err
			} else if platform != "" {
				out[id] = platform
			}
		}
		return out, nil
	}
	check("batched")
	if len(asked) != 1 || !slices.Equal(asked[0], []string{"legacy", "plain", "switched", "unserved"}) {
		t.Errorf("asked for %q, want every unrouted conversation once", asked)
	}
	if got, err := x.m.currentPlatforms(t.Context(), nil); err != nil || len(got) != 0 || len(asked) != 1 {
		t.Errorf("no links: %q %v after %d lookups", got, err, len(asked))
	}
	x.m.d.Platforms = func(context.Context, []string) (map[string]string, error) { return nil, errors.New("unreadable") }
	if got, err := x.m.currentPlatforms(t.Context(), links); err == nil || got != nil {
		t.Errorf("unreadable batch = %q, %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := x.m.currentPlatforms(ctx, links); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled batch: %v", err)
	}
	// Like a single lookup, an unreadable route falls back to the session.
	x.m.d.Platforms = nil
	if _, err := x.m.d.DB.SQL().Exec(`ALTER TABLE pr_conversation_route RENAME TO gone`); err != nil {
		t.Fatal(err)
	}
	want = []string{"opencode", "opencode", "cnx_other", "opencode", "", "r-box:opencode", "opencode"}
	check("unreadable routes")
}

// One unreadable session must not hide the others where each is shown or
// refreshed by itself.
func TestFailedBatchFallsBackToSingleLookups(t *testing.T) {
	x := ownerFixture(t)
	for _, id := range []string{"good", "bad"} {
		if err := x.m.put(t.Context(), savedLink(id, 42)); err != nil {
			t.Fatal(err)
		}
	}
	unreadable := errors.New("unreadable")
	x.m.d.Platform = func(_ context.Context, id string) (string, error) {
		if id == "bad" {
			return "", unreadable
		}
		return "opencode", nil
	}
	x.m.d.Platforms = func(context.Context, []string) (map[string]string, error) { return nil, unreadable }
	links, err := x.m.links(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	due := x.m.dueStatuses(t.Context(), links)
	if len(due) != 1 || len(due[0].links) != 1 || due[0].links[0].SessionID != "good" || due[0].links[0].Platform != "opencode" {
		t.Errorf("status refresh = %+v", due)
	}
	list, err := x.m.readOverview(t.Context(), false)
	if err != nil || len(list.rows) != 1 || len(list.rows[0].Sessions) != 2 {
		t.Fatalf("overview = %+v, %v", list.rows, err)
	}
	for _, s := range list.rows[0].Sessions {
		if s.Reachable != (s.SessionID == "good") {
			t.Errorf("session %+v", s)
		}
	}
}

// Readers of many links resolve all their conversations at once.
func TestLinkReadersResolvePlatformsInOneLookup(t *testing.T) {
	x := ownerFixture(t)
	for i := range 20 {
		l := savedLink(fmt.Sprintf("s%d", i), i+1)
		l.Watching = i%2 == 0
		if err := x.m.put(t.Context(), l); err != nil {
			t.Fatal(err)
		}
	}
	// The overview starts a status refresh that would add its own lookups.
	x.m.sidebar.workers.Close()
	batches, singles := 0, 0
	x.m.d.Platform = func(context.Context, string) (string, error) { singles++; return "opencode", nil }
	x.m.d.Platforms = func(_ context.Context, ids []string) (map[string]string, error) {
		batches++
		out := map[string]string{}
		for _, id := range ids {
			out[id] = "opencode"
		}
		return out, nil
	}
	links, err := x.m.links(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	for name, read := range map[string]func() (int, error){
		"linked sessions": func() (int, error) {
			links, err := x.m.LocalLinkedSessions(t.Context(), "github.com", "team/repo", nil)
			return len(links), err
		},
		"sidebar snapshot": func() (int, error) {
			links, _, err := x.m.readPlatformLinks(t.Context(), "opencode")
			return len(links), err
		},
		"overview": func() (int, error) {
			list, err := x.m.readOverview(t.Context(), false)
			return len(list.rows), err
		},
		"status refresh": func() (int, error) { return 2 * len(x.m.dueStatuses(t.Context(), links)), nil },
		"counts": func() (int, error) {
			counts, err := x.m.BackgroundCounts(t.Context())
			return 2 * len(counts), err
		},
	} {
		batches, singles = 0, 0
		if n, err := read(); err != nil || n != 20 || batches != 1 || singles != 0 {
			t.Errorf("%s: %d links, %d batches, %d single lookups, %v", name, n, batches, singles, err)
		}
	}
}

// The sweep looks only at links it can act on: watched ones, those with a
// notice that is not delivered yet, and hub links that belong to a machine.
func TestSweepReadsOnlyActionableLinks(t *testing.T) {
	x := ownerFixture(t)
	watched, pending, merged, closed := savedLink("watched", 1), savedLink("pending", 2), savedLink("merged", 3), savedLink("closed", 4)
	watched.Watching = true
	pending.Pending, merged.Pending, closed.Pending = "update", "merged update", "closed update"
	merged.PR.Status, closed.PR.Status = "merged", "closed"
	links := []Link{watched, pending, merged, closed}
	for i := range 20 {
		l := savedLink(fmt.Sprintf("idle-%d", i), 10+i)
		l.PR.Status = []string{"open", "merged", "closed", ""}[i%4]
		links = append(links, l)
	}
	for _, l := range links {
		if err := x.m.put(t.Context(), l); err != nil {
			t.Fatal(err)
		}
	}
	var resolved []string
	x.m.d.Changed = nil // announcing a change resolves its platform too
	x.m.d.Platform = func(_ context.Context, id string) (string, error) {
		resolved = append(resolved, id)
		return "opencode", nil
	}
	x.m.sweep(t.Context())
	slices.Sort(resolved)
	if want := []string{"closed", "merged", "pending", "watched"}; !slices.Equal(resolved, want) {
		t.Errorf("resolved %q, want %q", resolved, want)
	}
	slices.Sort(x.sent)
	if want := []string{"closed update", "merged update", "update"}; !slices.Equal(x.sent, want) {
		t.Errorf("delivered %q, want %q", x.sent, want)
	}
	if x.f.reads != 1 {
		t.Errorf("read the forge %d times, want once for the watched link", x.f.reads)
	}
}

// A link an older hub saved for a remote session moves to the session's owner,
// watched or not.
func TestSweepTransfersUnwatchedLegacyLinks(t *testing.T) {
	hub, owner, bridge := bridgeFixtures(t)
	l := savedLink("s1", 42)
	l.Platform, l.RemoteID = "r-box:opencode", "box"
	if err := hub.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	bridge.err = platforms.ErrRemoteOffline
	hub.m.sweep(t.Context())
	if links, err := hub.m.links(t.Context(), ""); err != nil || len(links) != 1 {
		t.Fatalf("offline owner: hub kept %+v, %v", links, err)
	}
	bridge.err = nil
	hub.m.sweep(t.Context())
	if links, err := hub.m.links(t.Context(), ""); err != nil || len(links) != 0 {
		t.Fatalf("hub kept %+v, %v", links, err)
	}
	if moved := ownerLink(t, owner); moved.Number != 42 || moved.Watching {
		t.Fatalf("owner received %+v", moved)
	}
}

// Both queries must keep using an index, or they parse the payload of every
// saved link. A changed predicate needs a new index in a new migration.
func TestBatchQueriesUseTheirIndexes(t *testing.T) {
	db := statetest.Open(t, Schema)
	for _, tc := range []struct {
		query, want string
		args        []any
	}{
		{linkColumns + sweepWhere + linkOrder, "USING INDEX session_pull_request_sweep", nil},
		{linkedPageSQL, "USING INDEX session_pull_request_repo (host=? AND repo=?", []any{"github.com", "team/repo", "[1]"}},
	} {
		rows, err := db.ReadOnlySQL().Query(`EXPLAIN QUERY PLAN `+tc.query, tc.args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(plan, "\n"), tc.want) {
			t.Errorf("plan %q does not contain %q", plan, tc.want)
		}
	}
}

// A sweep with nothing to do costs one statement, however many links are saved.
func TestIdleSweepUsesOneStatement(t *testing.T) {
	exporter := testutil.RecordSQL(t)
	x := ownerFixture(t)
	for i := range 20 {
		if err := x.m.put(t.Context(), savedLink(fmt.Sprintf("idle-%d", i), i+1)); err != nil {
			t.Fatal(err)
		}
	}
	exporter.Reset()
	x.m.sweep(t.Context())
	queries := 0
	for _, span := range exporter.GetSpans() {
		if span.Name == "sql.conn.query" {
			queries++
		}
	}
	if queries != 1 {
		t.Fatalf("idle sweep used %d statements, want 1", queries)
	}
}

// 9,000 settled links of 2.8 KB and none watched. Resolving a platform is free
// here, so this shows only the cost of reading the links.
func BenchmarkIdleSweep(b *testing.B) {
	db := statetest.Open(b, Schema)
	seedLinks(b, db.SQL(), 9000, 2800)
	if _, err := db.SQL().Exec(`DELETE FROM session_pull_request WHERE session_id NOT LIKE 'settled-%'`); err != nil {
		b.Fatal(err)
	}
	m := New(Deps{DB: db, Platform: platformOf("opencode")})
	b.ReportAllocs()
	for b.Loop() {
		m.sweep(b.Context())
	}
}
