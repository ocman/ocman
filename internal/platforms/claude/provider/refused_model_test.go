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

// The joined turn can end while Claude is still asked about the model. Its
// result then waits for the follow-up, so the refusal has to end the turn.
func TestRefusedModelChangeSettlesATurnThatEndedMeanwhile(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_REFUSE_MODEL", "nope")
	gate := filepath.Join(t.TempDir(), "gate")
	h := startLive(t, writeFixture(t, `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"assistant","message":{"id":"working","content":[{"type":"text","text":"WORKING"}]}}}
{"direction":"wait","message":"`+gate+`"}
{"direction":"stdout","message":{"type":"result","subtype":"success"}}
{"direction":"stdin","message":{"type":"control_request","request":{"subtype":"set_model"}}}
{"direction":"stdin","message":{"type":"user"}}
`), func(o *Options) { o.IdleTimeout = time.Hour })
	id := h.create(t)
	h.send(t, id, "long task")
	waitFor(t, "first reply", func() bool { return h.visible(id, "WORKING") })
	if err := h.adapter.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: "second", Model: "anthropic/nope"}); err != nil {
		t.Fatal(err)
	}
	state := func() (pending int, busy bool) {
		h.live.mu.Lock()
		defer h.live.mu.Unlock()
		if p := h.live.procs[id]; p != nil {
			return len(p.pending), p.busy
		}
		return 0, false
	}
	waitFor(t, "follow-up joined", func() bool { n, _ := state(); return n == 1 })
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session settled", func() bool { _, _, n := h.events.get(id); return n == 1 })
	if _, busy := state(); busy || h.procs() != 1 {
		t.Fatalf("busy = %v with %d children, want one idle child", busy, h.procs())
	}
}

// Nothing runs, but the process holds a schedule that a stop would end.
func TestRefusedModelChangeKeepsSchedules(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_REFUSE_MODEL", "nope")
	h := startLive(t, writeFixture(t, `{"direction":"stdin","message":{"type":"user"}}
`+stopHookRow("stop-1", `[{"id":"c1","schedule":"0 * * * *","recurring":true,"prompt":"tick"}]`)+`
{"direction":"stdout","message":{"type":"result","subtype":"success"}}
{"direction":"stdin","message":{"type":"control_request","request":{"subtype":"set_model"}}}
{"direction":"stdin","message":{"type":"user"}}
`), func(o *Options) { o.IdleTimeout = time.Hour })
	id := h.create(t)
	h.send(t, id, "every hour, tick")
	waitFor(t, "first turn", func() bool { _, _, n := h.events.get(id); return n == 1 })
	if err := h.adapter.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: "second", Model: "anthropic/nope"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "refusal settled", func() bool { _, _, n := h.events.get(id); return n == 2 })
	if h.procs() != 1 || !h.visible(id, "no such model") {
		t.Fatalf("%d children, want the scheduled one kept and the refusal shown", h.procs())
	}
}

// Claude can answer while its SDK still runs. The child stays busy until the
// SDK reports idle, or another session could evict it mid-run.
func TestRefusedModelChangeWaitsForTheSDKToGoIdle(t *testing.T) {
	for name, tc := range map[string]struct {
		result string
		want   db.SessionStatus
	}{
		"succeeded": {`{"direction":"stdout","message":{"type":"result","subtype":"success"}}`, db.StatusDone},
		"failed":    {`{"direction":"stdout","message":{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["first failed"]}}`, db.StatusError},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("FAKE_CLAUDE_REFUSE_MODEL", "nope")
			dir := t.TempDir()
			gate, idle := filepath.Join(dir, "gate"), filepath.Join(dir, "idle")
			h := startLive(t, writeFixture(t, `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"system","subtype":"session_state_changed","state":"running"}}
{"direction":"stdout","message":{"type":"assistant","message":{"id":"working","content":[{"type":"text","text":"WORKING"}]}}}
{"direction":"wait","message":"`+gate+`"}
`+tc.result+`
{"direction":"stdin","message":{"type":"control_request","request":{"subtype":"set_model"}}}
{"direction":"wait","message":"`+idle+`"}
{"direction":"stdout","message":{"type":"system","subtype":"session_state_changed","state":"idle"}}
{"direction":"stdin","message":{"type":"user"}}
`), func(o *Options) { o.IdleTimeout = time.Hour })
			id := h.create(t)
			h.send(t, id, "long task")
			waitFor(t, "first reply", func() bool { return h.visible(id, "WORKING") })
			if err := h.adapter.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: "second", Model: "anthropic/nope"}); err != nil {
				t.Fatal(err)
			}
			child := func() (pending int, busy bool) {
				h.live.mu.Lock()
				defer h.live.mu.Unlock()
				if p := h.live.procs[id]; p != nil {
					return len(p.pending), p.busy
				}
				return 0, false
			}
			waitFor(t, "follow-up joined", func() bool { n, _ := child(); return n == 1 })
			if err := os.WriteFile(gate, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "refusal shown", func() bool { return h.visible(id, "no such model") })
			time.Sleep(50 * time.Millisecond)
			if _, busy := child(); !busy {
				t.Fatal("the child was released while its SDK still ran")
			}
			if err := os.WriteFile(idle, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "session settled", func() bool { _, _, n := h.events.get(id); return n == 1 })
			_, busy := child()
			h.live.mu.Lock()
			status := h.live.status[id].Status
			h.live.mu.Unlock()
			if busy || status != tc.want {
				t.Fatalf("busy = %v, status = %v; want an idle child and %v", busy, status, tc.want)
			}
		})
	}
}
