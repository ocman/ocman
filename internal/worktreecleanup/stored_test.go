package worktreecleanup

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/statev2"
	"github.com/ocman/ocman/internal/statev2/statev2test"
)

// storedFixture has one archived session, s1, of a platform that is not
// registered. A second platform, "live", is.
type storedFixture struct {
	*fixture
	stored *StoredSessions
	live   *platformtest.Fake
}

func newStoredFixture(t *testing.T) (*storedFixture, string) {
	t.Helper()
	f := newStoredFixtureTB(t)
	id := f.add(t, "gone", "s1", "", testPath)
	f.archiveOn(t, "gone", id)
	return f, id
}

func newStoredFixtureTB(t testing.TB) *storedFixture {
	t.Helper()
	f := &storedFixture{fixture: newFixture(t, sessioncatalog.Schema), live: &platformtest.Fake{PlatformID: "live"}}
	catalog, err := sessioncatalog.New(f.store)
	if err != nil {
		t.Fatal(err)
	}
	f.stored = &StoredSessions{History: statev2test.Open(t), Catalog: catalog, Owner: "owner", Halts: f.store.SessionHalts,
		Connection: func(context.Context, string, string) (string, error) { return "", nil }}
	f.m.d.Stored, f.m.d.Entries = f.stored, legacyEntry(f.live)
	f.h.beforeRemove = func(ctx context.Context, req hostsvc.CleanupWorktreeRequest) error {
		_, release, err := f.m.AdmitCleanup(ctx, req)
		if err == nil {
			release()
		}
		return err
	}
	return f
}

// add stores a session whose last turn finished normally.
func (f *storedFixture) add(t testing.TB, platform, native, parent, dir string) string {
	t.Helper()
	source := sessioncatalog.Source{OwnerID: "owner", Platform: platform, SourceKey: platform + "-source"}
	if _, err := f.stored.Catalog.Reconcile(t.Context(), source, []sessioncatalog.NativeSession{{ID: native, ParentID: parent, Directory: dir}}); err != nil {
		t.Fatal(err)
	}
	row, err := f.stored.Catalog.FindBinding(t.Context(), sessioncatalog.Binding{OwnerID: "owner", Platform: platform, SourceKey: source.SourceKey, NativeID: native})
	if err != nil {
		t.Fatal(err)
	}
	instance := statev2.Instance{ID: platform, OwnerID: "owner", Platform: platform, SourceKey: source.SourceKey}
	if err := f.stored.History.RegisterInstance(t.Context(), instance); err != nil {
		t.Fatal(err)
	}
	if _, err := f.stored.History.Commit(t.Context(), statev2.Batch{
		Session: statev2.Session{Key: statev2.Key{InstanceID: platform, SessionID: row.ID}, Directory: dir, ParentID: row.ParentID, UpdatedAt: 30, ReadFormat: statev2.ConversationReadFormat},
		Messages: []statev2.Message{
			{ID: "u", Role: "user", ConversationVisible: true, CreatedAt: 10, Extensions: json.RawMessage(`{"role":"user"}`)},
			{ID: "a", Role: "assistant", ConversationVisible: true, Finish: "stop", CompletedAt: 25, CreatedAt: 20, Position: 1, Extensions: json.RawMessage(`{"role":"assistant","finish":"stop"}`)},
		},
	}); err != nil {
		t.Fatal(err)
	}
	return row.ID
}

func (f *storedFixture) archiveOn(t *testing.T, platform, id string) {
	t.Helper()
	if err := f.store.ArchiveSession(t.Context(), platform, id, 30); err != nil {
		t.Fatal(err)
	}
	at := f.now.Add(-retention - time.Hour).UnixMilli()
	if _, err := f.store.SQL().ExecContext(t.Context(), `UPDATE archived_session SET archived_at=? WHERE session_id=?`, at, id); err != nil {
		t.Fatal(err)
	}
}

func (f *storedFixture) observe(t *testing.T, platform string, seen map[string]statev2.SidebarObservation) {
	t.Helper()
	scope := statev2.Instance{OwnerID: "owner", Platform: platform, SourceKey: platform + "-source"}
	if err := f.stored.History.BeginSidebarGeneration(t.Context(), scope, "run"); err != nil {
		t.Fatal(err)
	}
	if err := f.stored.History.ReplaceSidebarObservations(t.Context(), scope, "run", 1, seen); err != nil {
		t.Fatal(err)
	}
}

func TestSweepUsesStoredSessionsOfRemovedPlatforms(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, *storedFixture, string)
		want  int
	}{
		{"archived", nil, 1},
		{"unarchived sibling on another removed platform", func(t *testing.T, f *storedFixture, _ string) { f.add(t, "older", "s2", "", testPath) }, 0},
		{"unarchived sibling on a connected platform", func(t *testing.T, f *storedFixture, _ string) { f.add(t, "live", "s2", "", testPath) }, 0},
		{"archived sibling on a connected platform", func(t *testing.T, f *storedFixture, _ string) {
			f.archiveOn(t, "live", f.add(t, "live", "s2", "", testPath))
		}, 1},
		{"connected sibling has an open question", func(t *testing.T, f *storedFixture, _ string) {
			id := f.add(t, "live", "s2", "", testPath)
			f.archiveOn(t, "live", id)
			f.observe(t, "live", map[string]statev2.SidebarObservation{id: {PendingQuestion: true}})
		}, 0},
		{"connected sibling is busy", func(t *testing.T, f *storedFixture, _ string) {
			id := f.add(t, "live", "s2", "", testPath)
			f.archiveOn(t, "live", id)
			f.observe(t, "live", map[string]statev2.SidebarObservation{id: {Status: "busy"}})
		}, 0},
		{"connected sibling runs a service", func(t *testing.T, f *storedFixture, _ string) {
			id := f.add(t, "live", "s2", "", testPath)
			f.archiveOn(t, "live", id)
			f.observe(t, "live", map[string]statev2.SidebarObservation{id: {BackgroundServices: 1}})
		}, 0},
		{"leftover observation of a removed platform", func(t *testing.T, f *storedFixture, id string) {
			f.observe(t, "gone", map[string]statev2.SidebarObservation{id: {Status: "busy", BackgroundTasks: 1}})
		}, 1},
		{"queued message", func(t *testing.T, f *storedFixture, id string) { queueFor(t, f.fixture, "gone", id) }, 0},
		{"queued message under a removed connection", func(t *testing.T, f *storedFixture, id string) {
			f.stored.Connection = func(context.Context, string, string) (string, error) { return "cnx_gone", nil }
			queueFor(t, f.fixture, "cnx_gone", id)
		}, 0},
		{"connected platform has not finished importing", func(_ *testing.T, f *storedFixture, _ string) {
			f.m.d.Ready = func(string) bool { return false }
		}, 0},
		{"connection lookup fails", func(_ *testing.T, f *storedFixture, _ string) {
			f.stored.Connection = func(context.Context, string, string) (string, error) { return "", errors.New("unreadable") }
		}, 0},
		{"halts unreadable", func(_ *testing.T, f *storedFixture, _ string) {
			f.stored.Halts = func(context.Context) (map[string]int64, error) { return nil, errors.New("unreadable") }
		}, 0},
		{"history unreadable", func(_ *testing.T, f *storedFixture, _ string) { _ = f.stored.History.Close() }, 0},
		{"session unknown to ocman", func(_ *testing.T, f *storedFixture, _ string) {
			f.live.SessionIdentitiesFn = func(context.Context) ([]db.Session, error) {
				return []db.Session{{ID: "new", Directory: testPath}}, nil
			}
		}, 0},
		{"platform cannot list its sessions", func(_ *testing.T, f *storedFixture, _ string) {
			f.live.SessionIdentitiesFn = func(context.Context) ([]db.Session, error) { return nil, errors.New("offline") }
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, id := newStoredFixture(t)
			if tc.setup != nil {
				tc.setup(t, f, id)
			}
			f.sweep(t, tc.want)
		})
	}
}

func TestStoredSessionsRouteStatusAndActivity(t *testing.T) {
	f, gone := newStoredFixture(t)
	parent := f.add(t, "live", "parent", "", "/repo")
	child := f.add(t, "live", "child", "parent", testPath)
	f.observe(t, "live", map[string]statev2.SidebarObservation{child: {Status: "busy", PendingPermission: true}})
	if _, err := f.store.RecordSessionHalt(t.Context(), child, "permission", "p1", 99); err != nil {
		t.Fatal(err)
	}
	f.stored.Connection = func(_ context.Context, platform, _ string) (string, error) { return "cnx_" + platform, nil }
	rows, err := f.stored.Read(t.Context(), func(route string) bool { return route == "cnx_live" })
	if err != nil || len(rows) != 3 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	find := func(id string) StoredSession {
		return rows[slices.IndexFunc(rows, func(s StoredSession) bool { return s.ID == id })]
	}
	if s := find(gone); s.Platform != "gone" || s.Route != "cnx_gone" || s.Status != db.StatusDone || activityStamp(s.Session) != 30 {
		t.Errorf("removed platform = %+v", s)
	}
	if s := find(child); s.Route != "cnx_live" || s.Status != db.StatusWaiting || !s.PendingPermission || !s.SourceChild || s.LastHaltAt != 99 {
		t.Errorf("child = %+v", s)
	}
	if s := find(parent); !s.PendingPermission || s.LastHaltAt != 99 {
		t.Errorf("parent misses its child's prompt: %+v", s)
	}
	// Without named connections, adapters are registered by platform.
	rows, err = f.stored.Read(t.Context(), func(route string) bool { return route == "live" })
	if err != nil || find(child).Route != "live" {
		t.Errorf("legacy route = %+v, %v", rows, err)
	}
}

func TestRemovalAcceptsIdleSessionOfRemovedPlatform(t *testing.T) {
	f, id := newStoredFixture(t)
	if err := f.store.UnarchiveSession(t.Context(), "gone", id); err != nil {
		t.Fatal(err)
	}
	_, release, err := f.m.AdmitRemoval(t.Context(), hostsvc.WorktreeRemovalRequest{Path: testPath})
	if err != nil {
		t.Fatal(err)
	}
	release()
	if err := f.store.EnqueueMessage(t.Context(), state.QueuedMessage{ID: "q", Platform: "gone", SessionID: id, Text: "held", ImagesJSON: "[]"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.m.AdmitRemoval(t.Context(), hostsvc.WorktreeRemovalRequest{Path: testPath}); err == nil {
		t.Fatal("removed a checkout with queued work")
	}
}

var _ platforms.RuntimeSessionReader = (*platformtest.Fake)(nil)
