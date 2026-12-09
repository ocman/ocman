package backend

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// When the spool refuses a settlement and its escalation alike, the session
// reports an error in memory instead of busy, refuses sends with a retryable
// error, never claims idle, and settles once the spool recovers.
func TestUnwritableSpoolReportsStuckSettlement(t *testing.T) {
	fastSettleRetry(t)
	b, _ := lagSession(t)
	s := b.get(fakeID)
	tr := beginTestTurn(t, b, s, "agy-live-stuck")
	restore := breakSpool(t, b)
	done := runUnsent(b, s, tr)
	deadline := time.Now().Add(5 * time.Second)
	for b.lifecycle(s).Status != db.StatusError && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := b.lifecycle(s).Status; got != db.StatusError {
		t.Fatalf("lifecycle status %s while settlement cannot be persisted, want error", got)
	}
	b.mu.Lock()
	owned := s.turn == tr
	b.mu.Unlock()
	if !owned || !b.sup.Active(fakeID) {
		t.Fatal("an unpersisted settlement released the turn")
	}
	err := b.send(t.Context(), s, platforms.SendMessageRequest{Message: "again"})
	var status providersupervisor.StatusError
	if errors.Is(err, platforms.ErrBusy) || !errors.As(err, &status) || status.Status != http.StatusServiceUnavailable {
		t.Fatalf("send during stuck settlement = %v, want a retryable 503", err)
	}
	restore()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("settlement was not retried once the spool recovered")
	}
	if got := b.lifecycle(s).Status; got != db.StatusInterrupted || b.sup.Active(fakeID) {
		t.Fatalf("status %s, active %v after recovery", got, b.sup.Active(fakeID))
	}
}
