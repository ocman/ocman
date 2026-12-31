package worktreecleanup

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

const (
	usesTestPath = "ocm_uses"
	elsewhere    = "ocm_elsewhere"
)

func newScopeFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.p.SessionList = []db.Session{
		{ID: usesTestPath, Directory: testPath, TimeUpdated: 100, Status: db.StatusDone},
		{ID: elsewhere, Directory: "/projects/.worktrees/repo/session-2", TimeUpdated: 100, Status: db.StatusDone},
	}
	f.archive(t, usesTestPath, f.now.Add(-retention-time.Hour))
	return f
}

// proceeds reports whether begin gets its lease now, without waiting for release.
func proceeds(t *testing.T, begin func() (func(), error)) (now bool, finish func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		release, err := begin()
		if err != nil {
			t.Error(err)
			return
		}
		release()
	}()
	select {
	case <-done:
		now = true
	case <-time.After(100 * time.Millisecond):
	}
	return now, func() { <-done }
}

func (f *fixture) message(t *testing.T, id string) func() (func(), error) {
	return func() (func(), error) {
		_, release, err := f.m.BeginSession(t.Context(), f.p, id)
		return release, err
	}
}

func (f *fixture) terminal(t *testing.T, dir string) func() (func(), error) {
	return func() (func(), error) {
		_, release, err := f.m.BeginDirectory(t.Context(), dir)
		return release, err
	}
}

func TestRemovalsPauseOnlyTheirOwnCheckout(t *testing.T) {
	for name, remove := range map[string]func(*testing.T, *fixture, func()){
		"sweep": func(t *testing.T, f *fixture, during func()) {
			f.h.beforeRemove = func(ctx context.Context, req hostsvc.CleanupWorktreeRequest) error {
				_, release, err := f.m.AdmitCleanup(ctx, req)
				if err != nil {
					return err
				}
				defer release()
				during()
				return nil
			}
			f.sweep(t, 1)
		},
		"hub request": func(t *testing.T, f *fixture, during func()) {
			_, release, err := f.m.AdmitCleanup(t.Context(), hostsvc.CleanupWorktreeRequest{
				WorktreeCheckpoint: hostsvc.WorktreeCheckpoint{Project: "/projects/repo", Path: testPath, Branch: "retained", Head: "abc"},
				Sessions:           []hostsvc.WorktreeSessionCheck{{Platform: "fake", SessionID: usesTestPath, TimeUpdated: 100}},
			})
			if err != nil {
				t.Fatal(err)
			}
			during()
			release()
		},
		"on request": func(t *testing.T, f *fixture, during func()) {
			_, release, err := f.m.AdmitRemoval(t.Context(), hostsvc.WorktreeRemovalRequest{Path: testPath})
			if err != nil {
				t.Fatal(err)
			}
			during()
			release()
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newScopeFixture(t)
			var finish []func()
			ran := false
			remove(t, f, func() {
				ran = true
				for what, begin := range map[string]func() (func(), error){
					"another session":         f.message(t, elsewhere),
					"terminal in the project": f.terminal(t, "/projects/repo"),
					"terminal in a sibling":   f.terminal(t, "/projects/.worktrees/repo/session-2"),
					"other owner, same path": func() (func(), error) {
						_, r, err := f.m.BeginOwnerDirectory(t.Context(), "box", testPath)
						return r, err
					},
				} {
					now, done := proceeds(t, begin)
					finish = append(finish, done)
					if !now {
						t.Errorf("%s waited for an unrelated removal", what)
					}
				}
				for what, begin := range map[string]func() (func(), error){
					"its session":        f.message(t, usesTestPath),
					"terminal inside it": f.terminal(t, testPath+"/pkg"),
				} {
					now, done := proceeds(t, begin)
					finish = append(finish, done)
					if now {
						t.Errorf("%s went ahead during the removal", what)
					}
				}
			})
			for _, done := range finish {
				done()
			}
			if !ran {
				t.Fatal("nothing was removed")
			}
		})
	}
}

// A session can resume in another directory than the one cleanup knows it by.
func TestMessageWaitsForTheCheckoutItsSessionResumesIn(t *testing.T) {
	f := newScopeFixture(t)
	rememberFixture(t, f)
	f.p.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: testPath}}, nil
	}
	_, release := f.store.WorktreeMaintenance(t.Context(), state.DirectoryScope("local", testPath, usesTestPath))
	now, finish := proceeds(t, f.message(t, elsewhere))
	if now {
		t.Error("a message went ahead while the checkout it resumes in was removed")
	}
	release()
	finish()
	if len(f.h.restored) != 1 {
		t.Errorf("restored %d checkouts, want the removed one", len(f.h.restored))
	}
	assertActivityLeaseReleased(t, f)
}

// The lease holds back the sessions known when it was taken, so one that turns
// up while waiting for it is not covered.
func TestRemovalRefusesASessionThatStartedMeanwhile(t *testing.T) {
	started := []db.Session{
		{ID: usesTestPath, Directory: testPath, TimeUpdated: 100, Status: db.StatusDone},
		{ID: "ocm_new", Directory: testPath, TimeUpdated: 100, Status: db.StatusDone},
	}
	t.Run("local", func(t *testing.T) {
		f := newScopeFixture(t)
		reads := 0
		f.p.SessionsFn = func(context.Context, string, int64) ([]db.Session, error) {
			if reads++; reads == 1 {
				return started[:1], nil
			}
			return started, nil
		}
		if _, _, err := f.m.AdmitRemoval(t.Context(), hostsvc.WorktreeRemovalRequest{Path: testPath}); err == nil || !strings.Contains(err.Error(), "started using this worktree") {
			t.Errorf("AdmitRemoval = %v, want a refusal for the new session", err)
		}
		assertActivityLeaseReleased(t, f)
	})
	t.Run("remote", func(t *testing.T) {
		f := newToolFixture(t)
		entries := remoteEntries(f.fixture, started[0])
		later := remoteEntries(f.fixture, started...)
		reads := 0
		f.m.d.Entries = func() []platforms.RegistryEntry {
			if reads++; reads == 1 {
				return entries()
			}
			return later()
		}
		if got, text, _ := f.remove(t, "box"); got.Removed || len(f.box.requests) != 0 {
			t.Errorf("remote removal = %s", text)
		}
		assertActivityLeaseReleased(t, f.fixture)
	})
}
