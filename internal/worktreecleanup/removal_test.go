package worktreecleanup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

func guardOf(err error) string {
	var refusal *git.WorktreeRefusal
	if errors.As(err, &refusal) {
		return refusal.Guard
	}
	return ""
}

func queueFor(t *testing.T, f *fixture, platform, session string) {
	t.Helper()
	if err := f.store.EnqueueMessage(t.Context(), state.QueuedMessage{ID: "q-" + session, Platform: platform, SessionID: session, Text: "held", ImagesJSON: "[]"}); err != nil {
		t.Fatal(err)
	}
}

func TestAdmitRemovalGuards(t *testing.T) {
	for _, tc := range []struct {
		name, guard string
		setup       func(*testing.T, *fixture)
		caller      string
	}{
		{name: "idle session, neither archived nor old", setup: func(t *testing.T, f *fixture) {
			if err := f.store.UnarchiveSession(t.Context(), "fake", "s1"); err != nil {
				t.Fatal(err)
			}
			if err := f.m.touchDirectory(t.Context(), "local", testPath); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "no sessions", setup: func(_ *testing.T, f *fixture) { f.p.SessionList = nil }},
		{name: "busy session elsewhere", caller: "/projects/repo", setup: func(_ *testing.T, f *fixture) {
			f.p.SessionList = append(f.p.SessionList, db.Session{ID: "other", Directory: testPath + "0", Status: db.StatusBusy})
		}},
		{name: "another machine's session at the same path", setup: func(_ *testing.T, f *fixture) {
			f.m.d.Entries = remoteEntries(f, db.Session{ID: "r1", Directory: testPath, Status: db.StatusBusy})
		}},
		{name: "caller's checkout", guard: git.GuardCallerCheckout, caller: testPath},
		{name: "caller below the checkout", guard: git.GuardCallerCheckout, caller: testPath + "/internal"},
		{name: "busy", guard: git.GuardSessionBusy, setup: func(_ *testing.T, f *fixture) { f.p.SessionList[0].Status = db.StatusBusy }},
		{name: "busy in a subdirectory", guard: git.GuardSessionBusy, setup: func(_ *testing.T, f *fixture) {
			f.p.SessionList = append(f.p.SessionList, db.Session{ID: "nested", Directory: testPath + "/sub", Status: db.StatusBusy})
		}},
		{name: "busy subagent", guard: git.GuardSessionBusy, setup: func(_ *testing.T, f *fixture) {
			f.p.SessionList = append(f.p.SessionList, db.Session{ID: "child", ParentID: "s1", SourceChild: true, Directory: testPath, Status: db.StatusBusy})
		}},
		{name: "background task", guard: git.GuardSessionBusy, setup: func(_ *testing.T, f *fixture) { f.p.SessionList[0].BackgroundTaskCount = 1 }},
		{name: "live turn not stored yet", guard: git.GuardSessionBusy, setup: func(_ *testing.T, f *fixture) { f.p.Live = &platforms.LiveState{Status: "busy"} }},
		{name: "lifecycle says busy", guard: git.GuardSessionBusy, setup: func(_ *testing.T, f *fixture) {
			f.p.lifecycle = &platforms.SessionLifecycle{Status: db.StatusBusy}
		}},
		{name: "waiting", guard: git.GuardSessionWaiting, setup: func(_ *testing.T, f *fixture) { f.p.SessionList[0].Status = db.StatusWaiting }},
		{name: "permission", guard: git.GuardSessionWaiting, setup: func(_ *testing.T, f *fixture) { f.p.SessionList[0].PendingPermission = true }},
		{name: "question", guard: git.GuardSessionWaiting, setup: func(_ *testing.T, f *fixture) { f.p.SessionList[0].PendingQuestion = true }},
		{name: "live question not stored yet", guard: git.GuardSessionWaiting, setup: func(_ *testing.T, f *fixture) { f.p.Live = &platforms.LiveState{PendingQuestion: true} }},
		{name: "lifecycle says waiting", guard: git.GuardSessionWaiting, setup: func(_ *testing.T, f *fixture) {
			f.p.lifecycle = &platforms.SessionLifecycle{Status: db.StatusWaiting}
		}},
		{name: "queued", guard: git.GuardSessionQueued, setup: func(t *testing.T, f *fixture) { queueFor(t, f, "fake", "s1") }},
		{name: "queued on the platform", guard: git.GuardSessionQueued, setup: func(_ *testing.T, f *fixture) { f.p.native = []platforms.NativeQueuedMessage{{ID: "held"}} }},
		{name: "external", guard: git.GuardSessionExternal, setup: func(_ *testing.T, f *fixture) {
			f.p.lifecycle = &platforms.SessionLifecycle{Status: db.StatusDone, ReadOnly: true}
		}},
		{name: "started elsewhere and not continued yet", guard: git.GuardSessionExternal, setup: func(_ *testing.T, f *fixture) {
			f.p.lifecycle = &platforms.SessionLifecycle{Status: db.StatusDone, External: true}
		}},
		{name: "open in the agent's own program", guard: git.GuardSessionBusy, setup: func(_ *testing.T, f *fixture) { f.p.open = []string{testPath + "/sub"} }},
		{name: "another checkout open", setup: func(_ *testing.T, f *fixture) { f.p.open = []string{testPath + "0"} }},
		{name: "open sessions unreadable", guard: git.GuardUnverified, setup: func(_ *testing.T, f *fixture) { f.p.openErr = errors.New("unreadable") }},
		{name: "stale status", guard: git.GuardUnverified, setup: func(_ *testing.T, f *fixture) { f.p.SessionList[0].Stale = true }},
		{name: "inventory failed", guard: git.GuardUnverified, setup: func(_ *testing.T, f *fixture) { f.p.SessionsErr = errors.New("offline") }},
		{name: "lifecycle failed", guard: git.GuardUnverified, setup: func(_ *testing.T, f *fixture) { f.p.lifecycleErr = errors.New("offline") }},
		{name: "queue unreadable", guard: git.GuardUnverified, setup: func(t *testing.T, f *fixture) { execFixtureSQL(t, f, "DROP TABLE queued_message") }},
		{name: "session not imported yet", guard: git.GuardUnverified, setup: func(_ *testing.T, f *fixture) {
			f.p.SessionIdentitiesFn = func(context.Context) ([]db.Session, error) {
				return []db.Session{{ID: "new", Directory: testPath}}, nil
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			if tc.setup != nil {
				tc.setup(t, f)
			}
			_, release, err := f.m.AdmitRemoval(t.Context(), hostsvc.WorktreeRemovalRequest{Dir: "/projects/repo", Path: testPath, CallerDirectory: tc.caller})
			if guardOf(err) != tc.guard || (err == nil) != (tc.guard == "") {
				t.Fatalf("AdmitRemoval = %v, want guard %q", err, tc.guard)
			}
			if err == nil {
				release()
			}
			assertActivityLeaseReleased(t, f)
		})
	}
}

func remoteEntries(f *fixture, rows ...db.Session) func() []platforms.RegistryEntry {
	remote := &cleanupPlatform{Fake: f.p.Fake}
	fake := *f.p.Fake
	fake.PlatformID, fake.SessionList = "r-box:fake", rows
	remote.Fake = &fake
	return func() []platforms.RegistryEntry {
		return []platforms.RegistryEntry{{Key: "fake", Platform: f.p}, {Key: "r-box:fake", Platform: remote}}
	}
}

// Git reports real paths, but a session may have been started through a symlink.
func TestAdmitRemovalFollowsSymlinks(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, alias := filepath.Join(root, "real"), filepath.Join(root, "alias")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	f.p.SessionList[0].Directory, f.p.SessionList[0].Status = alias, db.StatusBusy
	if _, _, err := f.m.AdmitRemoval(t.Context(), hostsvc.WorktreeRemovalRequest{Path: real}); guardOf(err) != git.GuardSessionBusy {
		t.Errorf("busy session behind a symlink = %v", err)
	}
	f.p.SessionList[0].Status = db.StatusDone
	if _, _, err := f.m.AdmitRemoval(t.Context(), hostsvc.WorktreeRemovalRequest{Path: real}); guardOf(err) != git.GuardUnverified {
		t.Errorf("idle session that could not get its checkout back = %v", err)
	}
	if _, _, err := f.m.AdmitRemoval(t.Context(), hostsvc.WorktreeRemovalRequest{Path: real, CallerDirectory: alias}); guardOf(err) != git.GuardCallerCheckout {
		t.Errorf("caller behind a symlink = %v", err)
	}
}

func TestAdmitRemovalWaitsForAdmittedWork(t *testing.T) {
	f := newFixture(t)
	_, release := f.store.WorktreeActivity(t.Context(), state.WorktreeScope{})
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, _, err := f.m.AdmitRemoval(ctx, hostsvc.WorktreeRemovalRequest{Path: testPath}); guardOf(err) != git.GuardUnverified {
		t.Fatalf("admitted beside other work: %v", err)
	}
	release()
	if _, _, err := New(Deps{}).AdmitRemoval(t.Context(), hostsvc.WorktreeRemovalRequest{Path: testPath}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("admitted without durable state: %v", err)
	}
}

func TestRecordRemovalLetsIdleSessionsResume(t *testing.T) {
	f := newFixture(t)
	// A receipt from an earlier removal at this path must not win.
	rememberFixture(t, f)
	if err := f.m.outcome(t.Context(), "local", testPath, "", true); err != nil {
		t.Fatal(err)
	}
	checkpoint := hostsvc.WorktreeCheckpoint{Project: "/projects/repo", Path: testPath, Branch: "current", Head: "def"}
	if err := f.m.RecordRemoval(t.Context(), checkpoint, func() error {
		got, err := f.m.checkpoint(t.Context(), "local", testPath)
		if err != nil || got == nil || *got != checkpoint {
			t.Errorf("receipt during removal = %+v, %v", got, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, release, err := f.m.BeginSession(t.Context(), f.p, "s1")
	if err != nil {
		t.Fatal(err)
	}
	release()
	if len(f.h.restored) != 1 || f.h.restored[0] != checkpoint {
		t.Fatalf("restored %+v, want %+v", f.h.restored, checkpoint)
	}
}

func TestRecordRemovalFailures(t *testing.T) {
	f := newFixture(t)
	checkpoint := hostsvc.WorktreeCheckpoint{Project: "/projects/repo", Path: testPath, Branch: "current", Head: "def"}
	refused := errors.New("git refused")
	if err := f.m.RecordRemoval(t.Context(), checkpoint, func() error { return refused }); !errors.Is(err, refused) {
		t.Fatalf("lost the removal failure: %v", err)
	}
	var reason string
	var removedAt int64
	if err := f.store.SQL().QueryRow(`SELECT reason, removed_at FROM worktree_cleanup_checkout`).Scan(&reason, &removedAt); err != nil || reason != "git refused" || removedAt != 0 {
		t.Fatalf("recorded %q at %d, %v", reason, removedAt, err)
	}
	// Nothing could recreate a detached checkout, so a receipt would only block it.
	checkpoint.Branch = ""
	if err := f.m.RecordRemoval(t.Context(), checkpoint, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got, err := f.m.checkpoint(t.Context(), "local", testPath); err != nil || got != nil {
		t.Fatalf("detached receipt = %+v, %v", got, err)
	}
	checkpoint.Branch = "current"
	if err := f.m.RecordRemoval(t.Context(), checkpoint, func() error {
		execFixtureSQL(t, f, "DROP TABLE worktree_cleanup_checkout")
		return nil
	}); err != nil {
		t.Fatalf("a removed checkout was reported as kept: %v", err)
	}
	if err := f.m.RecordRemoval(t.Context(), checkpoint, func() error { t.Error("removed without a receipt"); return nil }); err == nil {
		t.Fatal("ignored the missing receipt")
	}
}
