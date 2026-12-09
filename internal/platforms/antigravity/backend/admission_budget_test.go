package backend

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// A prompt that cannot fit the snapshot budget is refused at admission,
// before a turn starts, rather than accepted and then retracted.
func TestSendRefusesPromptBeyondSnapshotBudget(t *testing.T) {
	b, _ := lagSession(t)
	s := b.get(fakeID)
	full := messageView{id: "agy-live-full:1", role: "assistant", text: strings.Repeat("x", maxSnapshotBytes), created: 1}
	b.mu.Lock()
	s.retained = append(s.retained, settledTurn{prefix: "agy-live-full", baseline: baseline{known: true},
		view: []messageView{full}, settled: time.Now()})
	b.mu.Unlock()
	err := b.send(t.Context(), s, platforms.SendMessageRequest{Message: "hello"})
	var status providersupervisor.StatusError
	if !errors.As(err, &status) || status.Status != http.StatusConflict {
		t.Fatalf("send = %v, want 409", err)
	}
	b.mu.Lock()
	started := s.turn != nil
	b.mu.Unlock()
	if started || b.sup.Active(fakeID) || b.lifecycle(s).Status == db.StatusBusy {
		t.Fatal("a prompt beyond the snapshot budget started a turn")
	}
}
