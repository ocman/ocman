package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

type compactTestPlatform struct {
	*fakePlatform
	calls   int
	query   platforms.SidebarQuery
	sources []platforms.SidebarSource
	rows    []db.Session
}

func (p *compactTestPlatform) SidebarSource(context.Context) (platforms.SidebarSource, error) {
	return platforms.SidebarSource{Owner: "owner", Platform: string(p.ID()), Source: "source", Generation: "g"}, nil
}
func (p *compactTestPlatform) SidebarSessionsFor(_ context.Context, sources []platforms.SidebarSource, q platforms.SidebarQuery) ([]db.Session, error) {
	p.calls++
	p.query = q
	p.sources = sources
	return p.rows, nil
}
func (p *compactTestPlatform) SidebarSessions(context.Context, platforms.SidebarQuery) ([]db.Session, error) {
	panic("owner-local platforms must be combined")
}

func (p *compactTestPlatform) RunningSessionCountFor(_ context.Context, sources []platforms.SidebarSource, q platforms.SidebarQuery) (int, error) {
	p.query, p.sources = q, sources
	count := 0
	for _, row := range p.rows {
		if row.Status == db.StatusBusy {
			count++
		}
	}
	return count, nil
}

func TestSidebarEndpointCountsRunningAndRejectsBadPages(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := &compactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "test"}, rows: []db.Session{{ID: "one", Status: db.StatusBusy}, {ID: "two", Status: db.StatusDone}}}
	reg.Register(p)
	w := httptest.NewRecorder()
	s.handleSessions(w, httptest.NewRequest(http.MethodGet, "/api/sessions?view=running-count", nil))
	var result struct{ Count int }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Count != 1 || p.calls != 0 {
		t.Fatalf("count=%+v %v body=%s", result, err, w.Body.String())
	}
	for _, query := range []string{"limit=-1", "offset=-1", "limit=10001", "offset=1000001"} {
		w := httptest.NewRecorder()
		s.handleSessions(w, httptest.NewRequest(http.MethodGet, "/api/sessions?view=sidebar&"+query, nil))
		if w.Code != 400 {
			t.Fatalf("%s status=%d", query, w.Code)
		}
	}
}

func TestSidebarSearchBackfillsPastPluginRunsAndHandoffs(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	cat, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		t.Fatal(err)
	}
	root, _, err := cat.Reserve(t.Context(), sessioncatalog.Reservation{
		OwnerID: "owner", Platform: "old", Directory: "/repo", RequestKey: "plugin-root", Origin: sessioncatalog.Plugin, OriginID: "sample", PayloadHash: strings.Repeat("a", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	const active = "ocm_00000000-0000-4000-8000-000000000022"
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, root.ID, root.ID, root.ID, active); err != nil {
		t.Fatal(err)
	}
	p := &compactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "test"}, rows: []db.Session{
		{ID: "regular", Origin: "user", TimeUpdated: 1}, {ID: active, Origin: "user", TimeUpdated: 500},
	}}
	for i := range 110 {
		p.rows = append(p.rows, db.Session{ID: fmt.Sprintf("plugin-%d", i), Origin: "plugin", TimeUpdated: int64(i + 2)})
	}
	reg.Register(p)
	for query, want := range map[string][]string{
		"limit=100&excludePluginSessions=1": {"regular"},
		"limit=1":                           {root.ID},
	} {
		w := httptest.NewRecorder()
		s.handleSessions(w, httptest.NewRequest(http.MethodGet, "/api/sessions?view=sidebar&"+query, nil))
		var rows []db.Session
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s (%v)", query, w.Code, w.Body, err)
		}
		var got []string
		for _, row := range rows {
			got = append(got, row.ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: got %v, want %v", query, got, want)
		}
	}
}

type remoteCompactTestPlatform struct {
	*fakePlatform
	query platforms.SidebarQuery
	rows  []db.Session
}

func (p *remoteCompactTestPlatform) SidebarSessions(_ context.Context, q platforms.SidebarQuery) ([]db.Session, error) {
	p.query = q
	return p.rows, nil
}

func TestSidebarStickyPageKeepsVisibleRowsBeyondLimit(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := &compactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "test"}, rows: []db.Session{
		{ID: "newest", TimeUpdated: 30, Status: db.StatusDone},
		{ID: "newer", TimeUpdated: 20, Status: db.StatusDone},
		{ID: "old", TimeUpdated: 10, Status: db.StatusDone},
		{ID: "pinned", TimeUpdated: 9, Status: db.StatusDone, Pinned: true},
		{ID: "busy", TimeUpdated: 8, Status: db.StatusBusy},
		{ID: "snoozed", TimeUpdated: 7, Status: db.StatusDone, SnoozedUntil: 99},
		{ID: "permission", TimeUpdated: 6, Status: db.StatusWaiting, PendingPermission: true},
		{ID: "question", TimeUpdated: 5, Status: db.StatusWaiting, PendingQuestion: true},
		{ID: "background", TimeUpdated: 4, Status: db.StatusDone, BackgroundTaskCount: 1},
		{ID: "older", TimeUpdated: 3, Status: db.StatusDone},
	}}
	reg.Register(p)
	for query, want := range map[string][]string{
		"limit=2&sticky=1": {"newest", "newer", "pinned", "busy", "snoozed", "permission", "question", "background"},
		"limit=2":          {"newest", "newer"},
	} {
		w := httptest.NewRecorder()
		s.handleSessions(w, httptest.NewRequest(http.MethodGet, "/api/sessions?view=sidebar&"+query, nil))
		var rows []db.Session
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || w.Code != 200 {
			t.Fatalf("%s: status=%d err=%v", query, w.Code, err)
		}
		got := make([]string, len(rows))
		for i, row := range rows {
			got[i] = row.ID
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s rows = %v, want %v", query, got, want)
		}
		if p.query.Sticky != strings.Contains(query, "sticky") {
			t.Errorf("%s owner query sticky=%v", query, p.query.Sticky)
		}
	}
}

// boundedTestPlatform pages like an owner: rows beyond the limit return only
// when the hub names them as sticky identities.
type boundedTestPlatform struct{ compactTestPlatform }

func (p *boundedTestPlatform) SidebarSessionsFor(ctx context.Context, sources []platforms.SidebarSource, q platforms.SidebarQuery) ([]db.Session, error) {
	rows, err := p.compactTestPlatform.SidebarSessionsFor(ctx, sources, q)
	if q.Limit == 0 || len(rows) <= q.Limit {
		return rows, err
	}
	page := slices.Clone(rows[:q.Limit])
	for _, row := range rows[q.Limit:] {
		if slices.Contains(q.StickyIDs, row.ID) {
			page = append(page, row)
		}
	}
	return page, err
}

// PR watches are application background work that owner SQL cannot see.
func TestSidebarStickyPageKeepsWatchedSessionsBeyondLimit(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := &boundedTestPlatform{compactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "test"}, rows: []db.Session{
		{ID: "newest", Platform: "test", TimeUpdated: 30, Status: db.StatusDone},
		{ID: "newer", Platform: "test", TimeUpdated: 20, Status: db.StatusDone},
		{ID: "watched", Platform: "test", TimeUpdated: 10, Status: db.StatusDone},
		{ID: "old", Platform: "test", TimeUpdated: 5, Status: db.StatusDone},
	}}}
	reg.Register(p)
	remote := &remoteCompactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "r-remote:test"}}
	reg.Register(remote)
	seedPRWatch(t, s, "test", "watched", true)
	seedPRWatch(t, s, "other", "foreign", true)
	seedPRWatch(t, s, "r-remote:test", "remote-watched", true)
	rows, err := s.sidebarSessionRows(t.Context(), platforms.SidebarQuery{Limit: 2, Sticky: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, row := range rows {
		got[row.ID] = row.BackgroundTaskCount
	}
	if len(rows) != 3 || got["watched"] != 1 {
		t.Fatalf("rows = %v, want newest, newer and watched with its watch", got)
	}
	// Watches are identities, never IncludeIDs: they must not bypass filters.
	if !slices.Equal(p.query.StickyIDs, []string{"watched"}) || len(p.query.IncludeIDs) != 0 {
		t.Fatalf("local page = %+v", p.query)
	}
	if !slices.Equal(remote.query.StickyIDs, []string{"remote-watched"}) || len(remote.query.IncludeIDs) != 0 {
		t.Fatalf("remote page = %+v", remote.query)
	}
	if rows, err := s.sidebarSessionRows(t.Context(), platforms.SidebarQuery{Limit: 2}, false); err != nil || len(rows) != 2 || len(p.query.StickyIDs) != 0 {
		t.Fatalf("plain page = %d rows, query %+v, %v", len(rows), p.query, err)
	}
	if ids, err := s.SidebarWatchIDs(t.Context(), "test"); err != nil || !slices.Equal(ids, []string{"watched"}) {
		t.Fatalf("owner watch IDs = %v, %v", ids, err)
	}
}
