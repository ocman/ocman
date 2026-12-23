package server

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// sidebarFlagsRemote returns fresh rows per read, like an owner connection.
type sidebarFlagsRemote struct {
	*remoteCompactTestPlatform
}

func (p *sidebarFlagsRemote) SidebarSessions(_ context.Context, q platforms.SidebarQuery) ([]db.Session, error) {
	p.query = q
	return slices.Clone(p.rows), nil
}

func (p *sidebarFlagsRemote) RunningSessionCount(_ context.Context, q platforms.SidebarQuery) (int, error) {
	p.query = q
	return len(q.IncludeIDs), nil
}

func newSidebarFlagsRemote(rows ...db.Session) *sidebarFlagsRemote {
	return &sidebarFlagsRemote{&remoteCompactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "r-box:test"}, rows: rows}}
}

// seedSidebarFlagHistory retains display state for sessions no page shows.
func seedSidebarFlagHistory(tb testing.TB, s *Server, seen, archived int) {
	tb.Helper()
	for table, n := range map[string]int{
		"seen_session(platform,session_id,session_time_updated,seen_at)":         seen,
		"archived_session(platform,session_id,session_time_updated,archived_at)": archived,
	} {
		if _, err := s.stateDB.SQL().Exec(`WITH RECURSIVE n(x) AS (SELECT 1 WHERE ?1>0 UNION ALL SELECT x+1 FROM n WHERE x<?1)
			INSERT INTO `+table+` SELECT 'r-box:test','history-'||x,x,x FROM n`, n); err != nil {
			tb.Fatal(err)
		}
	}
}

func TestSidebarRemoteFlagsDecorateAndFilterRows(t *testing.T) {
	const platform, since = "r-box:test", 100
	until := time.Now().Add(time.Hour).UnixMilli()
	for mode, resurfaced := range map[string]bool{"halt": false, "activity": true} {
		t.Run(mode, func(t *testing.T) {
			s, reg := newSessionsTestServer(t)
			row := func(id, dir string, updated int64, status db.SessionStatus) db.Session {
				return db.Session{ID: id, RemoteID: "box", Directory: dir, TimeUpdated: updated, Status: status}
			}
			remote := newSidebarFlagsRemote(
				row("plain", "/repo", 50, db.StatusDone),
				row("seen", "/repo", 51, db.StatusDone),
				row("stale-seen", "/repo", 52, db.StatusDone),
				row("pinned", "/repo", 53, db.StatusDone),
				row("snoozed", "/repo", 54, db.StatusDone),
				row("archived-old", "/repo", 55, db.StatusDone),
				row("archived-pinned", "/repo", 56, db.StatusDone),
				row("archived-recent", "/repo", 200, db.StatusDone),
				row("resurfaced-done", "/repo", 57, db.StatusDone),
				// Still running after the archive: only activity mode resurfaces it.
				row("archived-busy", "/repo", 58, db.StatusBusy),
				row("project-old", "/gone", 59, db.StatusDone),
				row("project-newer", "/gone", 300, db.StatusDone),
			)
			reg.Register(remote)
			ctx, store := t.Context(), s.stateDB
			for _, err := range []error{
				store.SetSetting(ctx, "session.archive_resurface", mode),
				store.MarkSessionSeen(ctx, platform, "seen", 51),
				store.MarkSessionSeen(ctx, platform, "stale-seen", 10),
				store.PinSession(ctx, platform, "pinned"),
				store.PinSession(ctx, platform, "archived-pinned"),
				store.SnoozeSession(ctx, platform, "snoozed", until),
				store.ArchiveSession(ctx, platform, "archived-old", 55),
				store.ArchiveSession(ctx, platform, "archived-pinned", 56),
				store.ArchiveSession(ctx, platform, "archived-recent", 200),
				store.ArchiveSession(ctx, platform, "resurfaced-done", 40),
				store.ArchiveSession(ctx, platform, "archived-busy", 40),
				// The same IDs under another owner never decorate these rows.
				store.PinSession(ctx, "r-other:test", "plain"),
				store.ArchiveSession(ctx, "r-other:test", "plain", 50),
			} {
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := store.SQL().Exec(`INSERT INTO archived_project(remote_id,project_root,archived_at) VALUES('box','/gone',100),('local','/repo',1000)`); err != nil {
				t.Fatal(err)
			}
			rows, err := s.sidebarSessionRows(ctx, platforms.SidebarQuery{Since: since}, true)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, r := range rows {
				got[r.ID] = fmt.Sprintf("seen=%t@%d pinned=%t snoozed=%t archived=%t", r.Seen, r.SeenTimeUpdated, r.Pinned, r.SnoozedUntil == until, r.Archived)
			}
			want := map[string]string{
				"plain":           "seen=false@0 pinned=false snoozed=false archived=false",
				"seen":            "seen=true@51 pinned=false snoozed=false archived=false",
				"stale-seen":      "seen=false@10 pinned=false snoozed=false archived=false",
				"pinned":          "seen=false@0 pinned=true snoozed=false archived=false",
				"snoozed":         "seen=false@0 pinned=false snoozed=true archived=true",
				"archived-pinned": "seen=false@0 pinned=true snoozed=false archived=true",
				"archived-recent": "seen=false@0 pinned=false snoozed=false archived=true",
				"resurfaced-done": "seen=false@0 pinned=false snoozed=false archived=false",
				"archived-busy":   fmt.Sprintf("seen=false@0 pinned=false snoozed=false archived=%t", !resurfaced),
				"project-newer":   "seen=false@0 pinned=false snoozed=false archived=false",
			}
			for id, flags := range want {
				if got[id] != flags {
					t.Errorf("%s = %q, want %q", id, got[id], flags)
				}
			}
			if len(got) != len(want) {
				t.Errorf("rows = %v, want %d: archived-old and project-old fall outside the window", got, len(want))
			}
			include := slices.Sorted(slices.Values(remote.query.IncludeIDs))
			if !slices.Equal(include, []string{"archived-pinned", "pinned", "snoozed"}) {
				t.Errorf("IncludeIDs = %v", include)
			}
			if n, err := s.runningSessionCount(ctx, platforms.SidebarQuery{}); err != nil || n != 3 {
				t.Errorf("running count identities = %d, %v", n, err)
			}
		})
	}
}

// A switched conversation's flags live under its original platform and public
// ID, while its remote owner knows only the execution.
func TestSidebarRemoteConversationFlagsUseDurableKey(t *testing.T) {
	const root, binding = "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	until := time.Now().Add(time.Hour).UnixMilli()
	for name, tc := range map[string]struct {
		mark                      func(*Server) error
		included, pinned, snoozed bool
	}{
		"pin":     {func(s *Server) error { return s.stateDB.PinSession(t.Context(), "old", root) }, true, true, false},
		"snooze":  {func(s *Server) error { return s.stateDB.SnoozeSession(t.Context(), "old", root, until) }, true, false, true},
		"archive": {func(s *Server) error { return s.stateDB.ArchiveSession(t.Context(), "old", root, 5) }, false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			s, reg := newSessionsTestServer(t)
			remote := newSidebarFlagsRemote(db.Session{ID: binding, RemoteID: "box", Directory: "/repo", TimeUpdated: 5, Status: db.StatusDone})
			reg.Register(remote)
			if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'r-box:test',0,NULL)`, root, root, root, binding); err != nil {
				t.Fatal(err)
			}
			for _, err := range []error{
				tc.mark(s),
				s.stateDB.MarkSessionSeen(t.Context(), "old", root, 5),
				// Flags under the execution's own identity are not the conversation's.
				s.stateDB.MarkSessionSeen(t.Context(), "r-box:test", binding, 1),
			} {
				if err != nil {
					t.Fatal(err)
				}
			}
			rows, err := s.sidebarSessionRows(t.Context(), platforms.SidebarQuery{}, true)
			if err != nil || len(rows) != 1 {
				t.Fatalf("rows = %+v, %v", rows, err)
			}
			r := rows[0]
			if r.ID != root || !r.Seen || r.SeenTimeUpdated != 5 || r.Pinned != tc.pinned || (r.SnoozedUntil == until) != tc.snoozed || r.Archived == tc.pinned {
				t.Fatalf("row = %+v", r)
			}
			if slices.Contains(remote.query.IncludeIDs, binding) != tc.included {
				t.Fatalf("IncludeIDs = %v", remote.query.IncludeIDs)
			}
		})
	}
}

// disconnectingRemote unregisters itself once its page's flag identity has been
// resolved, like a connection that drops while the hub reads flags.
type disconnectingRemote struct {
	*sidebarFlagsRemote
	disconnect func()
	read       bool
}

func (p *disconnectingRemote) SidebarSessions(ctx context.Context, q platforms.SidebarQuery) ([]db.Session, error) {
	p.read = true
	return p.sidebarFlagsRemote.SidebarSessions(ctx, q)
}

func (p *disconnectingRemote) NativeKind() platforms.ID {
	if p.read {
		p.disconnect()
	}
	return "test"
}

func TestSidebarRemoteFlagsSurviveDisconnectAfterRead(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	remote := &disconnectingRemote{sidebarFlagsRemote: newSidebarFlagsRemote(
		db.Session{ID: "archived", RemoteID: "box", Directory: "/repo", TimeUpdated: 5, Status: db.StatusDone},
		db.Session{ID: "pinned", RemoteID: "box", Directory: "/repo", TimeUpdated: 4, Status: db.StatusDone},
	)}
	remote.disconnect = func() { reg.Unregister("r-box:test") }
	reg.Register(remote)
	if err := s.stateDB.ArchiveSession(t.Context(), "r-box:test", "archived", 5); err != nil {
		t.Fatal(err)
	}
	if err := s.stateDB.PinSession(t.Context(), "r-box:test", "pinned"); err != nil {
		t.Fatal(err)
	}
	rows, err := s.sidebarSessionRows(t.Context(), platforms.SidebarQuery{}, true)
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	if _, connected := reg.Get("r-box:test"); connected {
		t.Fatal("remote did not disconnect during the read")
	}
	if !rows[0].Archived || !rows[1].Pinned {
		t.Fatalf("disconnect dropped flags: archived=%t pinned=%t", rows[0].Archived, rows[1].Pinned)
	}
}

// Flag reads must cost what the page shows, not what the hub has retained.
func TestSidebarFlagCostIgnoresRetainedHistory(t *testing.T) {
	cost := func(history int) (page, count float64) {
		s, reg := newSessionsTestServer(t)
		reg.Register(newSidebarFlagsRemote(db.Session{ID: "shown", RemoteID: "box", Directory: "/repo", TimeUpdated: 1}))
		seedSidebarFlagHistory(t, s, history, history)
		measure := func(read func() error) float64 {
			return testing.AllocsPerRun(5, func() {
				if err := read(); err != nil {
					t.Fatal(err)
				}
			})
		}
		page = measure(func() error {
			_, err := s.sidebarSessionRows(t.Context(), platforms.SidebarQuery{}, true)
			return err
		})
		count = measure(func() error {
			_, err := s.runningSessionCount(t.Context(), platforms.SidebarQuery{})
			return err
		})
		return page, count
	}
	page, count := cost(0)
	const history = 5000
	largePage, largeCount := cost(history)
	// One allocation per ten retained rows is far above noise and far below a scan.
	if largePage > page+history/10 || largeCount > count+history/10 {
		t.Fatalf("allocations grew with history: page %.0f -> %.0f, count %.0f -> %.0f", page, largePage, count, largeCount)
	}
}

// The history matches a real hub: 6,054 seen, 19,451 archived and 5 pinned rows.
func BenchmarkSidebarRemoteFlags(b *testing.B) {
	for _, history := range []struct{ seen, archived int }{{0, 0}, {6054, 19451}} {
		s, reg := newSessionsTestServer(b)
		var rows []db.Session
		for i := range 500 {
			rows = append(rows, db.Session{ID: fmt.Sprintf("history-%d", i+1), RemoteID: "box", Directory: fmt.Sprintf("/repo-%d", i%20), TimeUpdated: int64(i + 1)})
		}
		reg.Register(newSidebarFlagsRemote(rows...))
		seedSidebarFlagHistory(b, s, history.seen, history.archived)
		for i := range 5 {
			if err := s.stateDB.PinSession(b.Context(), "r-box:test", rows[i].ID); err != nil {
				b.Fatal(err)
			}
		}
		for name, read := range map[string]func() error{
			"page-500": func() error {
				_, err := s.sidebarSessionRows(b.Context(), platforms.SidebarQuery{Limit: 500}, true)
				return err
			},
			"running-count": func() error {
				_, err := s.runningSessionCount(b.Context(), platforms.SidebarQuery{})
				return err
			},
		} {
			b.Run(fmt.Sprintf("%s/seen=%d,archived=%d", name, history.seen, history.archived), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if err := read(); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
