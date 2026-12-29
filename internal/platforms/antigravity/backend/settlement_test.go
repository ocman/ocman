package backend

import (
	"context"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
)

// beginTestTurn admits a turn the test settles itself through run.
func beginTestTurn(t *testing.T, b *backend, s *session, prefix string) *turn {
	t.Helper()
	tr := &turn{returned: make(chan struct{}), prefix: prefix, baseline: baseline{known: true}}
	tr.ctx, tr.cancel = context.WithCancel(b.ctx)
	if err := b.sup.BeginTurn(s.id, func() {
		b.mu.Lock()
		s.turn, s.status, s.view = tr, db.StatusBusy, nil
		b.mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	return tr
}

// runUnsent settles tr as a turn aborted before its prompt reached agy, on a
// worker the backend waits for when it stops.
func runUnsent(b *backend, s *session, tr *turn) <-chan struct{} {
	tr.cancel()
	done := make(chan struct{})
	b.work.Add(1)
	go func() {
		defer b.work.Done()
		defer close(done)
		b.run(nil, s, tr, "never sent", nil, nil, nil)
	}()
	return done
}

// A turn aborted before its prompt was sent settles exactly once and releases
// the session.
func TestUnsentTurnSettlesOnce(t *testing.T) {
	b, _ := lagSession(t)
	s := b.get(fakeID)
	tr := beginTestTurn(t, b, s, "agy-live-unsent")
	select {
	case <-runUnsent(b, s, tr):
	case <-time.After(5 * time.Second):
		t.Fatal("the turn did not settle")
	}
	if got := b.lifecycle(s).Status; got != db.StatusInterrupted || b.sup.Active(fakeID) {
		t.Fatalf("status %s, active %v after settlement", got, b.sup.Active(fakeID))
	}
	idles := 0
	for _, ev := range replay(t, b) {
		if ev.Type == "session.idle" {
			idles++
		}
	}
	if idles != 1 {
		t.Fatalf("published %d idle edges, want 1", idles)
	}
}
