package worktreecleanup

import (
	"context"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
)

// A turn that ended normally leaves its session waiting for the next message.
// Archiving it says there won't be one, so only a real prompt keeps the checkout.
func TestSweepRemovesArchivedSessionWaitingForNextMessage(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*fixture)
		want  int
	}{
		{"finished turn", nil, 1},
		{"stored permission", func(f *fixture) { f.p.SessionList[0].PendingPermission = true }, 0},
		{"stored question", func(f *fixture) { f.p.SessionList[0].PendingQuestion = true }, 0},
		{"stored background task", func(f *fixture) { f.p.SessionList[0].BackgroundTaskCount = 1 }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.p.SessionList[0].Status = db.StatusWaiting
			f.p.SessionIdentitiesFn = func(context.Context) ([]db.Session, error) { return f.p.SessionList, nil }
			f.p.lifecycle = &platforms.SessionLifecycle{Status: db.StatusWaiting}
			f.h.beforeRemove = func(ctx context.Context, req hostsvc.CleanupWorktreeRequest) error {
				_, release, err := f.m.AdmitCleanup(ctx, req)
				if err == nil {
					release()
				}
				return err
			}
			if tc.setup != nil {
				tc.setup(f)
			}
			f.sweep(t, tc.want)
		})
	}
}

// Every removal pauses session work, so a backlog is spread over several sweeps.
func TestSweepLimitsRemovalAttempts(t *testing.T) {
	f := newFixture(t)
	for _, id := range f.addCheckouts(maxRemovalAttempts) {
		f.archive(t, id, f.now.Add(-retention-1))
	}
	listed := &relistingHost{cleanupHost: f.h, entries: f.h.entries}
	router := hostsvc.NewRouter(listed)
	f.m.d.Router = func() *hostsvc.Router { return router }
	f.sweep(t, maxRemovalAttempts)
}
