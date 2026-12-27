package server

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// watchedRemote lists sessions and answers PR watch counts for its owner.
type watchedRemote struct {
	*ownerWatchPlatform
	rows   []db.Session
	onRead func() // runs while the hub reads watch counts
}

func (p *watchedRemote) PullRequestOperation(ctx context.Context, req platforms.PullRequestRequest) (platforms.PullRequestResponse, error) {
	if p.onRead != nil {
		p.onRead()
	}
	return p.ownerWatchPlatform.PullRequestOperation(ctx, req)
}

func (p *watchedRemote) SidebarSessions(context.Context, platforms.SidebarQuery) ([]db.Session, error) {
	return slices.Clone(p.rows), nil
}

func (p *watchedRemote) SessionLifecycle(context.Context, string) (*platforms.SessionLifecycle, error) {
	return &platforms.SessionLifecycle{Status: db.StatusDone, LatestMessageRole: "assistant", LatestMessageID: "answer"}, nil
}

func newWatchedRemote(rows []db.Session, counts map[string]int) *watchedRemote {
	return &watchedRemote{ownerWatchPlatform: &ownerWatchPlatform{fakePlatform: &fakePlatform{PlatformID: "r-box:test"}, counts: counts}, rows: rows}
}

func TestNotificationSnapshotsCountPRWatchesOnce(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := newWatchedRemote([]db.Session{{ID: "s1", Status: db.StatusWaiting, TimeUpdated: time.Now().UnixMilli()}}, map[string]int{"s1": 1})
	reg.Register(p)
	if entries, err := s.notificationEntries(t.Context(), 0, 500); err != nil || len(entries) != 1 || p.reads != 1 {
		t.Errorf("browser poll = %+v, %v after %d counts reads, want 1", entries, err, p.reads)
	}
	p.reads = 0
	if rows, err := s.pushSnapshot(t.Context()); err != nil || len(rows) != 1 || p.reads != 1 {
		t.Errorf("push snapshot = %+v, %v after %d counts reads, want 1", rows, err, p.reads)
	}
}

// A PR link keeps the public conversation ID when the conversation switches
// platform, while owners list the execution.
func TestSwitchedConversationKeepsWatchedArchive(t *testing.T) {
	const root, binding = "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	for _, platform := range []string{"test", "r-box:test"} {
		t.Run(platform, func(t *testing.T) {
			s, reg := newSessionsTestServer(t)
			ctx, now := t.Context(), time.Now().UnixMilli()
			if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'fake',0,1),(?,1,?,?,0,NULL)`, root, root, root, binding, platform); err != nil {
				t.Fatal(err)
			}
			rows := []db.Session{{ID: binding, Platform: platform, Status: db.StatusWaiting, TimeUpdated: now}}
			p := newWatchedRemote(rows, map[string]int{root: 1})
			if isLocalAdapter(&fakePlatform{PlatformID: platform}) {
				seedPRWatch(t, s, platform, root, true)
				reg.Register(&localSnapshotPlatform{compactTestPlatform: &compactTestPlatform{fakePlatform: &fakePlatform{PlatformID: platform}, rows: rows}})
			} else {
				reg.Register(p)
			}
			key := state.Key{Platform: "fake", SessionID: root}
			if err := s.stateDB.ArchiveSession(ctx, key.Platform, root, now-1); err != nil {
				t.Fatal(err)
			}
			listed, err := s.sidebarSessionRows(ctx, platforms.SidebarQuery{}, true)
			if err != nil || len(listed) != 1 || listed[0].ID != root || !listed[0].Archived || listed[0].BackgroundTaskCount != 1 {
				t.Errorf("sidebar lost the watch: %+v, %v", listed, err)
			}
			if rows, err := s.pushSnapshot(ctx); err != nil || len(rows) != 0 {
				t.Errorf("watched archive pushed: %+v, %v", rows, err)
			}
			if entries, err := s.notificationEntries(ctx, 0, 500); err != nil || len(entries) != 0 {
				t.Errorf("watched archive reached the browser: %+v, %v", entries, err)
			}
			if archived, err := s.stateDB.ArchivedSessions(ctx); err != nil || archived[key] == 0 {
				t.Errorf("watched archive was removed: %v, %v", archived, err)
			}

			// The watch settles: the finished turn resurfaces for good.
			p.counts = nil
			seedPRWatch(t, s, platform, root, false)
			if rows, err := s.pushSnapshot(ctx); err != nil || len(rows) != 1 {
				t.Errorf("settled conversation = %+v, %v", rows, err)
			}
			if archived, err := s.stateDB.ArchivedSessions(ctx); err != nil || len(archived) != 0 {
				t.Errorf("resurfaced archive was kept: %v, %v", archived, err)
			}
		})
	}
}

// localSnapshotPlatform is a local owner whose finished turns can be pushed.
type localSnapshotPlatform struct{ *compactTestPlatform }

func (p *localSnapshotPlatform) SidebarSessionsFor(context.Context, []platforms.SidebarSource, platforms.SidebarQuery) ([]db.Session, error) {
	return slices.Clone(p.rows), nil
}

func (p *localSnapshotPlatform) SessionLifecycle(context.Context, string) (*platforms.SessionLifecycle, error) {
	return &platforms.SessionLifecycle{Status: db.StatusDone, LatestMessageRole: "assistant", LatestMessageID: "answer"}, nil
}

// The local sidebar read matches project archives without folding worktrees,
// so it leaves this row visible. It must stay silent all the same.
func TestArchivedProjectSilencesWorktreeSession(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	if err := s.stateDB.ArchiveProject(t.Context(), state.LocalRemoteID, "/src/repo"); err != nil {
		t.Fatal(err)
	}
	row := db.Session{ID: "s1", Platform: "test", Directory: "/src/.worktrees/repo/topic", Status: db.StatusWaiting, TimeUpdated: time.Now().Add(-time.Hour).UnixMilli()}
	reg.Register(&localSnapshotPlatform{&compactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "test"}, rows: []db.Session{row}}})
	if rows, err := s.pushSnapshot(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("archived project pushed: %+v, %v", rows, err)
	}
	if entries, err := s.notificationEntries(t.Context(), 0, 500); err != nil || len(entries) != 0 {
		t.Fatalf("archived project reached the browser: %+v, %v", entries, err)
	}
}

// changingRemote runs a change while the hub reads its sessions.
type changingRemote struct {
	*watchedRemote
	change func()
}

func (p *changingRemote) SidebarSessions(ctx context.Context, q platforms.SidebarQuery) ([]db.Session, error) {
	p.change()
	return p.watchedRemote.SidebarSessions(ctx, q)
}

func TestSwitchDuringNotificationReadKeepsWatchedArchive(t *testing.T) {
	const root, second, third = "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002", "ocm_00000000-0000-4000-8000-000000000003"
	s, reg := newSessionsTestServer(t)
	now := time.Now().UnixMilli()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.stateDB.SQL().Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'fake',0,1),(?,1,?,'r-box:test',0,NULL)`, root, root, root, second)
	reg.Register(&changingRemote{newWatchedRemote([]db.Session{{ID: third, Status: db.StatusWaiting, TimeUpdated: now}}, map[string]int{root: 1}), func() {
		exec(`UPDATE session_segment SET end_count=1 WHERE root=? AND seq=1`, root)
		exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,2,?,'r-box:test',1,NULL)`, root, third)
	}})
	if err := s.stateDB.ArchiveSession(t.Context(), "fake", root, now-1); err != nil {
		t.Fatal(err)
	}
	if entries, err := s.notificationEntries(t.Context(), 0, 500); err != nil || len(entries) != 0 {
		t.Errorf("watched archive reached the browser: %+v, %v", entries, err)
	}
	if archived, err := s.stateDB.ArchivedSessions(t.Context()); err != nil || len(archived) != 1 {
		t.Errorf("watched archive was removed: %v, %v", archived, err)
	}
}

// goneRemote is a named connection that drops at one point of a sidebar read.
type goneRemote struct {
	*disconnectingRemote
	early bool // as it answers, instead of once its rows are being decorated
}

func (p *goneRemote) ID() platforms.ID { return "r-box:cnx_work" }

func (p *goneRemote) SidebarSessions(ctx context.Context, q platforms.SidebarQuery) ([]db.Session, error) {
	if p.early {
		p.disconnect()
	}
	return p.disconnectingRemote.SidebarSessions(ctx, q)
}

func TestDisconnectDuringNotificationReadKeepsSessionsSilent(t *testing.T) {
	const route, durable = "r-box:cnx_work", "r-box:test"
	for name, early := range map[string]bool{"before decoration": true, "after decoration": false} {
		t.Run(name, func(t *testing.T) {
			s, reg := newSessionsTestServer(t)
			remote := &goneRemote{early: early, disconnectingRemote: &disconnectingRemote{sidebarFlagsRemote: newSidebarFlagsRemote(
				db.Session{ID: "archived", RemoteID: "box", TimeUpdated: 5, Status: db.StatusWaiting},
				db.Session{ID: "seen", RemoteID: "box", TimeUpdated: 4, Status: db.StatusWaiting},
			)}}
			remote.disconnect = func() { reg.Unregister(route) }
			if err := reg.RegisterConnection(route, remote); err != nil {
				t.Fatal(err)
			}
			if err := s.stateDB.ArchiveSession(t.Context(), durable, "archived", 5); err != nil {
				t.Fatal(err)
			}
			if err := s.stateDB.MarkSessionSeen(t.Context(), durable, "seen", 4); err != nil {
				t.Fatal(err)
			}
			entries, err := s.notificationEntries(t.Context(), 0, 500)
			if _, connected := reg.Get(route); connected {
				t.Fatal("remote did not disconnect during the read")
			}
			if err != nil || len(entries) != 0 {
				t.Fatalf("disconnect alerted for read or archived sessions: %+v, %v", entries, err)
			}
		})
	}
}

func TestRestoreDuringNotificationReadKeepsDuePush(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	now := time.Now().UnixMilli()
	p := newWatchedRemote([]db.Session{{ID: "s1", Status: db.StatusWaiting, TimeUpdated: now}}, nil)
	p.onRead = func() {
		if err := s.stateDB.UnarchiveSession(t.Context(), "r-box:test", "s1"); err != nil {
			t.Error(err)
		}
	}
	reg.Register(p)
	if err := s.stateDB.ArchiveSession(t.Context(), "r-box:test", "s1", now); err != nil {
		t.Fatal(err)
	}
	const due = "ocman:r-box:test:s1:completed:answer"
	if relevant, err := s.pushRelevant(t.Context(), map[string]bool{due: true}); err != nil || !relevant[due] {
		t.Fatalf("restored session lost its due push: %v, %v", relevant, err)
	}
}
