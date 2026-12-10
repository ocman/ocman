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

// When the spool refuses a settlement and its escalation alike, the turn
// stays owned: lifecycle and runtime inventory keep reporting busy so reload
// and detach stay fenced, sends get a retryable conflict carrying the reason,
// nothing claims idle, and the turn settles once the spool recovers.
func TestUnwritableSpoolReportsStuckSettlement(t *testing.T) {
	fastSettleRetry(t)
	b, _ := lagSession(t)
	s := b.get(fakeID)
	tr := beginTestTurn(t, b, s, "agy-live-stuck")
	restore := breakSpool(t, b)
	done := runUnsent(b, s, tr)
	stuck := func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return tr.stuck
	}
	deadline := time.Now().Add(5 * time.Second)
	for !stuck() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !stuck() {
		t.Fatal("settlement never escalated")
	}
	if got := b.lifecycle(s).Status; got != db.StatusBusy {
		t.Fatalf("lifecycle status %s while the turn is still owned, want busy", got)
	}
	for _, row := range b.inventory("") {
		if row.ID == fakeID && !platforms.ReloadSessionActive(row) {
			t.Fatalf("runtime inventory lets reload proceed while the turn is owned: %+v", row)
		}
	}
	b.mu.Lock()
	owned := s.turn == tr
	b.mu.Unlock()
	if !owned || !b.sup.Active(fakeID) {
		t.Fatal("an unpersisted settlement released the turn")
	}
	err := b.send(t.Context(), s, platforms.SendMessageRequest{Message: "again"})
	var status providersupervisor.StatusError
	if !errors.As(err, &status) || status.Status != http.StatusConflict || status.Err == nil ||
		status.Err.Error() == platforms.ErrBusy.Error() {
		t.Fatalf("send during stuck settlement = %v, want a 409 explaining the retry", err)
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
