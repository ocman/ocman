package codexprovider

import (
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func (h *harness) start(id string) {
	h.t.Helper()
	if err := h.b.sup.BeginTurn(id, func() {
		h.b.mu.Lock()
		defer h.b.mu.Unlock()
		s := h.b.sessionLocked(id)
		s.running = true
		s.status = db.StatusBusy
		s.accepted++
	}); err != nil {
		h.t.Fatal(err)
	}
}

// Idle follows the turn's last upsert, and a turn settles exactly once.
func TestRemarksSettlementFollowsUpserts(t *testing.T) {
	h := newHarness(t, scripted)
	h.start("thr")
	if err := h.b.publishMessage("thr", map[string]any{"id": "msg_a", "sessionID": "thr", "role": "assistant"}, []map[string]any{{"id": "prt_a", "messageID": "msg_a", "sessionID": "thr", "type": "text", "text": "retained"}}); err != nil {
		t.Fatal(err)
	}
	h.b.settle("thr", db.StatusDone, 1)
	h.b.settle("thr", db.StatusError, 1) // a second end of the same turn
	h.next("message.part.updated", func(p map[string]any) bool { return part(p)["text"] == "retained" })
	h.next("session.idle", nil)
	if events := h.b.snapshot("thr"); events[len(events)-1].Type != "session.idle" {
		t.Fatal(events)
	}
	h.start("thr")
	h.next("session.status", func(p map[string]any) bool {
		if p["status"].(map[string]any)["type"] == "error" {
			t.Fatal("the turn settled twice")
		}
		return true
	})
}

// A recorded decision stands: neither repeating nor changing it is accepted.
func TestRemarksPromptAnsweredOnce(t *testing.T) {
	t.Setenv("FAKE_CODEX_APPROVAL", "1")
	h, _ := acpHarness(t)
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "hi"})
	id := h.next("permission.asked", nil)["id"].(string)
	if err := h.b.replyPermission(id, "once"); err != nil {
		t.Fatal(err)
	}
	for _, reply := range []string{"once", "reject"} {
		if err := h.b.replyPermission(id, reply); !errors.Is(err, platforms.ErrNotFound) {
			t.Fatalf("answering again with %s = %v", reply, err)
		}
	}
	if got := h.next("permission.replied", nil)["reply"]; got != "once" {
		t.Fatalf("recorded %v, want once", got)
	}
	h.next("session.idle", nil)
}
