package claudeprovider

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// A follow-up whose model Claude refuses fails alone; the turn it joined runs on.
func TestRefusedModelChangeLeavesTheRunningTurn(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_REFUSE_MODEL", "nope")
	gate := filepath.Join(t.TempDir(), "gate")
	h := startLive(t, writeFixture(t, `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"assistant","message":{"id":"working","content":[{"type":"text","text":"WORKING"}]}}}
{"direction":"stdin","message":{"type":"control_request","request":{"subtype":"set_model"}}}
{"direction":"wait","message":"`+gate+`"}
{"direction":"stdout","message":{"type":"assistant","message":{"id":"finished","content":[{"type":"text","text":"FINISHED"}]}}}
{"direction":"stdout","message":{"type":"result","subtype":"success"}}
{"direction":"stdin","message":{"type":"user"}}
`), func(o *Options) { o.IdleTimeout = time.Hour })
	id := h.create(t)
	h.send(t, id, "long task")
	waitFor(t, "first reply", func() bool { return h.visible(id, "WORKING") })
	if err := h.adapter.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: "second", Model: "anthropic/nope"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "refusal shown", func() bool { return h.visible(id, "no such model") })
	time.Sleep(50 * time.Millisecond)
	if s, _, n := h.events.get(id); h.procs() != 1 || n != 0 {
		t.Fatalf("running turn ended: status %v, %d idle edges, %d children", s, n, h.procs())
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "first turn finished", func() bool { s, _, n := h.events.get(id); return n == 1 && s != db.StatusBusy })
	if !h.visible(id, "FINISHED") {
		t.Fatal("the running turn lost its reply")
	}
}
