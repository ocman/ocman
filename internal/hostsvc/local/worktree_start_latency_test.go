package local

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/srvtiming"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/worktreecleanup"
)

type blockedStartInventory struct{ platforms.Platform }

func (*blockedStartInventory) WorktreeSessions(ctx context.Context) ([]db.Session, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestWarmWorktreeStartDoesNotReadHistory(t *testing.T) {
	repo := initRepo(t)
	store, err := state.Open(statetest.Path(t), worktreecleanup.Schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cleanup := worktreecleanup.New(worktreecleanup.Deps{
		Store: store,
		Entries: func() []platforms.RegistryEntry {
			return []platforms.RegistryEntry{{Key: "opencode", Platform: &blockedStartInventory{Platform: &platformtest.Fake{PlatformID: "opencode"}}}}
		},
	})
	runtime := &fakeRuntime{}
	h := New(Deps{
		Runtime: runtime, WorktreeActivity: cleanup.BeginDirectory,
		CreateSession: func(_ context.Context, _ platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
			return &platforms.CreateSessionResponse{ID: "created"}, nil
		},
	})
	t.Cleanup(h.Finalize)
	if _, err := h.EnsureRuntime(t.Context(), "opencode", repo); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	started := time.Now()
	result, err := h.CreateWorktreeSession(ctx, hostsvc.WorktreeSessionRequest{
		ProjectDir: repo, Branch: "latency", NewBranch: true, BaseRef: "main",
	})
	elapsed := time.Since(started)
	if err != nil || result == nil || elapsed >= time.Second {
		t.Fatalf("warm start exceeded one second: %s result=%+v err=%v", elapsed, result, err)
	}
	if runtime.launchCount() != 1 {
		t.Fatal("warm start relaunched the runtime")
	}
	t.Logf("warm worktree setup with real Git and fake native API: %s", elapsed)
}

func TestFailedWorktreeStartRecordsLeaseWait(t *testing.T) {
	for _, tc := range []struct {
		name      string
		admission error // of the second admission; nil blocks on the checkout
	}{{"checkout in use", nil}, {"second admission refused", errors.New("refused")}} {
		t.Run(tc.name, func(t *testing.T) {
			repo, err := git.ResolveRepoRoot(t.Context(), initRepo(t))
			if err != nil {
				t.Fatal(err)
			}
			timings := srvtiming.NewCollector()
			ctx, cancel := context.WithCancel(srvtiming.WithCollector(t.Context(), timings))
			defer cancel()
			admissions := 0
			h := New(Deps{Runtime: &fakeRuntime{}, WorktreeActivity: func(ctx context.Context, _ string) (context.Context, func(), error) {
				admissions++
				if admissions == 2 {
					return ctx, nil, tc.admission
				}
				return ctx, func() {
					if tc.admission == nil {
						cancel() // the caller gives up during the wait
					}
				}, nil
			}})
			t.Cleanup(h.Finalize)
			if tc.admission == nil {
				unlock, err := h.lockCheckout(t.Context(), git.WorktreePathFor(repo, "busy"))
				if err != nil {
					t.Fatal(err)
				}
				defer unlock()
			}
			want := tc.admission
			if want == nil {
				want = context.Canceled
			}
			if _, err := h.CreateWorktreeSession(ctx, hostsvc.WorktreeSessionRequest{ProjectDir: repo, Branch: "busy", NewBranch: true, BaseRef: "main"}); !errors.Is(err, want) {
				t.Fatalf("error = %v, want %v", err, want)
			}
			if got := strings.Count(timings.Header(), "worktree_lease;dur="); got != 1 {
				t.Errorf("recorded the lease %d times: %s", got, timings.Header())
			}
		})
	}
}
