package worktreecleanup

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/state"
)

func TestAdmitRollback(t *testing.T) {
	f := newFixture(t)
	admit := func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		_, release, err := f.m.AdmitRollback(ctx, testPath)
		if err == nil {
			release()
		}
		return err
	}
	if admit() == nil {
		t.Fatal("admitted while a session uses the checkout")
	}
	f.p.SessionList = []db.Session{{ID: "s2", Directory: "/projects/repo"}}
	if err := admit(); err != nil {
		t.Fatalf("unused checkout: %v", err)
	}
	// Another session's admitted work wins, and waiting for it blocks nobody.
	_, release := f.store.WorktreeActivity(t.Context(), state.WorktreeScope{})
	if err := admit(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("active work: %v", err)
	}
	release()
	ctx, release, err := f.m.AdmitRollback(t.Context(), testPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, nested, err := f.store.TryWorktreeMaintenance(ctx, state.WorktreeScope{}); err != nil {
		t.Fatalf("nested lease: %v", err)
	} else {
		nested()
	}
	release()
	if _, release, err := New(Deps{}).AdmitRollback(t.Context(), testPath); err != nil {
		t.Fatal(err)
	} else {
		release()
	}
}
