package server

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// Notification reads must cost what they list, not what the hub has retained.
func TestNotifyStateCostIgnoresRetainedHistory(t *testing.T) {
	cost := func(history int) (overlay, snapshot float64) {
		s := testServer(t)
		p := &pushTestPlatform{fakePlatform: &fakePlatform{PlatformID: "fake", SessionList: []db.Session{
			{ID: "shown", Platform: "fake", Status: db.StatusDone, TimeUpdated: time.Now().UnixMilli()},
		}}, life: &platforms.SessionLifecycle{Status: db.StatusDone, LatestMessageRole: "assistant", LatestMessageID: "answer"}}
		s.registry.Register(p)
		seedSidebarFlagHistory(t, s, history, history)
		overlay = testing.AllocsPerRun(5, func() {
			if err := s.applyNotifySessionState(t.Context(), []db.Session{p.SessionList[0]}); err != nil {
				t.Fatal(err)
			}
		})
		snapshot = testing.AllocsPerRun(5, func() {
			if rows, err := s.pushSnapshot(t.Context()); err != nil || len(rows) != 1 {
				t.Fatalf("snapshot = %v, %v", rows, err)
			}
		})
		return overlay, snapshot
	}
	const history = 5000
	overlay, snapshot := cost(0)
	largeOverlay, largeSnapshot := cost(history)
	// One allocation per ten retained rows is far above noise and far below a scan.
	if largeOverlay > overlay+history/10 || largeSnapshot > snapshot+history/10 {
		t.Fatalf("allocations grew with history: overlay %.0f -> %.0f, snapshot %.0f -> %.0f", overlay, largeOverlay, snapshot, largeSnapshot)
	}
}

func TestNotifyStateDecoratesListedSessions(t *testing.T) {
	const root, binding = "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	for mode, resurfaceBusy := range map[string]bool{"halt": false, "activity": true} {
		t.Run(mode, func(t *testing.T) {
			s, reg := newSessionsTestServer(t)
			// A remote connection's flags live under its native kind.
			const route, durable = "r-remote:cnx_work", "r-remote:claudecode"
			if err := reg.RegisterConnection(route, &namedRemoteFlagsPlatform{&remoteCompactTestPlatform{fakePlatform: &fakePlatform{PlatformID: route}}}); err != nil {
				t.Fatal(err)
			}
			seedSidebarFlagHistory(t, s, 10, 10)
			ctx, store := t.Context(), s.stateDB
			if _, err := store.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'fake',0,1),(?,1,?,'new',0,NULL)`, root, root, root, binding); err != nil {
				t.Fatal(err)
			}
			for _, err := range []error{
				store.SetSetting(ctx, archiveResurfaceKey, mode),
				store.MarkSessionSeen(ctx, "fake", "seen", 50),
				store.MarkSessionSeen(ctx, "fake", "stale", 40),
				store.MarkSessionSeen(ctx, "fake", "crashed", 50),
				store.ArchiveSession(ctx, "fake", "archived", 50),
				store.ArchiveSession(ctx, "fake", "finished", 40),
				store.ArchiveSession(ctx, "fake", "busy", 40),
				store.MarkSessionSeen(ctx, durable, "remote", 50),
				store.ArchiveSession(ctx, durable, "remote", 50),
				store.MarkSessionSeen(ctx, "fake", root, 50),
				store.ArchiveSession(ctx, "fake", root, 40),
				// Neither the execution's own identity nor another owner counts.
				store.MarkSessionSeen(ctx, "new", binding, 1),
				store.ArchiveSession(ctx, "r-other:fake", "plain", 99),
			} {
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := store.SQL().Exec(`INSERT INTO archived_project(remote_id,project_root,archived_at) VALUES('local','/gone',50)`); err != nil {
				t.Fatal(err)
			}
			row := func(platform, id, dir string, updated int64, status db.SessionStatus) db.Session {
				return db.Session{Platform: platform, ID: id, Directory: dir, TimeUpdated: updated, Status: status}
			}
			rows := []db.Session{
				row("fake", "plain", "/repo", 50, db.StatusDone),
				row("fake", "seen", "/repo", 50, db.StatusDone),
				row("fake", "stale", "/repo", 50, db.StatusDone),
				row("fake", "crashed", "/repo", 50, db.StatusInterrupted),
				row("fake", "archived", "/repo", 50, db.StatusDone),
				row("fake", "finished", "/repo", 50, db.StatusDone),
				row("fake", "busy", "/repo", 50, db.StatusBusy),
				row("fake", "project-old", "/gone", 50, db.StatusDone),
				row("fake", "project-new", "/gone", 51, db.StatusDone),
				row(route, "remote", "/repo", 50, db.StatusDone),
				row("new", binding, "/repo", 50, db.StatusDone),
			}
			if err := s.applyNotifySessionState(ctx, rows); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{
				"plain":       "seen=false@0 archived=false",
				"seen":        "seen=true@50 archived=false",
				"stale":       "seen=false@40 archived=false",
				"crashed":     "seen=false@50 archived=false",
				"archived":    "seen=false@0 archived=true",
				"finished":    "seen=false@0 archived=false",
				"busy":        fmt.Sprintf("seen=false@0 archived=%t", !resurfaceBusy),
				"project-old": "seen=false@0 archived=true",
				"project-new": "seen=false@0 archived=false",
				"remote":      "seen=true@50 archived=true",
				binding:       "seen=true@50 archived=false",
			}
			for _, r := range rows {
				if got := fmt.Sprintf("seen=%t@%d archived=%t", r.Seen, r.SeenTimeUpdated, r.Archived); got != want[r.ID] {
					t.Errorf("%s = %q, want %q", r.ID, got, want[r.ID])
				}
			}
			// Resurfacing removes the durable marker; other archives stay.
			archived, err := store.ArchivedSessions(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for key, kept := range map[state.Key]bool{
				{Platform: "fake", SessionID: "archived"}:        true,
				{Platform: "fake", SessionID: "finished"}:        false,
				{Platform: "fake", SessionID: "busy"}:            !resurfaceBusy,
				{Platform: "fake", SessionID: root}:              false,
				{Platform: durable, SessionID: "remote"}:         true,
				{Platform: "r-other:fake", SessionID: "plain"}:   true,
				{Platform: "r-box:test", SessionID: "history-1"}: true,
			} {
				if _, ok := archived[key]; ok != kept {
					t.Errorf("archive marker %v = %t, want %t", key, ok, kept)
				}
			}
		})
	}
}

// A failed flag read must fail the snapshot: an empty result would alert for
// sessions the user already read or archived.
func TestPushSnapshotFailsWhenNotifyStateIsUnreadable(t *testing.T) {
	// The error names the failed read, so the snapshot log can be acted on.
	const flags = "reading notification session flags: "
	for table, operation := range map[string]string{"seen_session": flags, "archived_session": flags, "archived_project": flags, "session_segment": ""} {
		t.Run(table, func(t *testing.T) {
			s := testServer(t)
			s.registry.Register(&pushTestPlatform{fakePlatform: &fakePlatform{PlatformID: "fake", SessionList: []db.Session{
				{ID: "shown", Platform: "fake", Status: db.StatusDone, TimeUpdated: time.Now().UnixMilli()},
			}}, life: &platforms.SessionLifecycle{Status: db.StatusDone, LatestMessageRole: "assistant", LatestMessageID: "answer"}})
			if _, err := s.stateDB.SQL().Exec(`ALTER TABLE ` + table + ` RENAME TO unreadable`); err != nil {
				t.Fatal(err)
			}
			if rows, err := s.pushSnapshot(t.Context()); err == nil || !strings.Contains(err.Error(), operation) {
				t.Fatalf("unreadable %s returned %v, %v", table, rows, err)
			}
		})
	}
}

// The history matches a real hub: 6,054 seen and 19,451 archived rows.
func BenchmarkNotifySessionState(b *testing.B) {
	for _, history := range []struct{ seen, archived int }{{0, 0}, {6054, 19451}} {
		b.Run(fmt.Sprintf("rows=500/seen=%d,archived=%d", history.seen, history.archived), func(b *testing.B) {
			s, _ := newSessionsTestServer(b)
			seedSidebarFlagHistory(b, s, history.seen, history.archived)
			rows := make([]db.Session, 500)
			for i := range rows {
				// Not newer than its archive, so no iteration resurfaces it.
				rows[i] = db.Session{ID: fmt.Sprintf("history-%d", i+1), Platform: "r-box:test", Directory: "/repo", TimeUpdated: int64(i + 1), Status: db.StatusDone}
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := s.applyNotifySessionState(b.Context(), rows); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
