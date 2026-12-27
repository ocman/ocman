package claudeprovider

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// However a turn ends, consumers get one idle edge carrying its outcome and the
// supervisor lets go of it. An event too large to publish cannot be sent again,
// so the turn it belongs to fails instead of staying busy.
func TestTurnSettlesOnceWhateverItsOutcome(t *testing.T) {
	oversized := strings.Repeat("a", providerprotocol.MaxEventBytes)
	turn := func(rows string) string {
		return `{"direction":"stdin","message":{"type":"user"}}` + "\n" + rows + "\n"
	}
	for _, tc := range []struct {
		name, rows string
		abort      bool
		want       db.SessionStatus
	}{
		{name: "success", want: db.StatusDone,
			rows: `{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false,"result":"done"}}`},
		{name: "error", want: db.StatusError,
			rows: `{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":true,"result":"API Error: 529 overloaded"}}`},
		{name: "cancel", want: db.StatusDone, abort: true, // a user abort is not a failure
			rows: `{"direction":"stdout","message":{"type":"assistant","message":{"id":"msg_1","model":"haiku","content":[{"type":"text","text":"working"}]}}}
{"direction":"stdin","message":{"type":"control_request","request":{"subtype":"interrupt"}}}
{"direction":"stdout","message":{"type":"result","is_error":true,"subtype":"error_during_execution"}}`},
		{name: "oversized reply", want: db.StatusError,
			rows: fmt.Sprintf(`{"direction":"stdout","message":{"type":"assistant","message":{"id":"msg_1","model":"haiku","content":[{"type":"text","text":%q}]}}}
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false,"result":"done"}}`, oversized)},
		{name: "oversized result", want: db.StatusError,
			rows: fmt.Sprintf(`{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false,"result":%q}}`, oversized)},
		{name: "oversized error", want: db.StatusError,
			rows: fmt.Sprintf(`{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":true,"result":%q}}`, oversized)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := startLive(t, writeFixture(t, turn(tc.rows)), nil)
			id := h.create(t)
			h.send(t, id, "go")
			if tc.abort {
				// Only a reply proves that Claude read the input before the interrupt.
				waitFor(t, "reply", func() bool {
					return slices.ContainsFunc(h.live.snapshot(id), func(e providerprotocol.Event) bool { return strings.Contains(string(e.Properties), "working") })
				})
				if err := h.adapter.Abort(t.Context(), platforms.AbortRequest{SessionID: id}); err != nil {
					t.Fatal(err)
				}
			}
			waitFor(t, "idle edge", func() bool { _, _, n := h.events.get(id); return n > 0 })
			waitFor(t, "supervisor released", func() bool { return !h.supervisorActive(id) })
			time.Sleep(100 * time.Millisecond) // a second edge would follow at once
			if status, _, idles := h.events.get(id); status != tc.want || idles != 1 {
				t.Fatalf("status = %s with %d idle edges, want %s and 1", status, idles, tc.want)
			}
			if life, err := h.adapter.SessionLifecycle(t.Context(), id); err != nil || life.Status != tc.want {
				t.Fatalf("lifecycle = %+v %v, want %s", life, err, tc.want)
			}
			if !drainIdle(t, h) {
				t.Fatal("the supervisor cannot drain")
			}
		})
	}
}

// A refused result belongs to the turn it ended: a turn accepted before the
// refusal keeps its child and its own outcome.
func TestRefusedResultLeavesTheNextTurnAlone(t *testing.T) {
	h, got := promptHarness(t, writeFixture(t, fmt.Sprintf(`{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false,"result":%q}}
{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false,"result":"second"}}
`, strings.Repeat("a", providerprotocol.MaxEventBytes))), nil)
	id := h.create(t)
	written := make(chan struct{}, 2)
	var once sync.Once
	setHook(t, func(point, _ string) {
		switch point {
		case "written":
			written <- struct{}{}
		case "result": // the first turn is over, its result not yet published
			once.Do(func() {
				<-written
				if err := h.adapter.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: "second"}); err != nil {
					t.Error(err)
				}
				<-written
			})
		}
	})
	h.send(t, id, "first")
	waitFor(t, "idle edge", func() bool { _, _, n := h.events.get(id); return n > 0 })
	waitFor(t, "supervisor released", func() bool { return !h.supervisorActive(id) })
	time.Sleep(100 * time.Millisecond) // a second edge would follow at once
	if status, _, idles := h.events.get(id); status != db.StatusDone || idles != 1 {
		t.Fatalf("status = %s with %d idle edges, want the second turn done and 1", status, idles)
	}
	if n := strings.Count(stdinLog(t), `"role":"user"`); n != 2 {
		t.Fatalf("one child received %d inputs, want both turns", n)
	}
	for _, p := range got.props("message.updated") {
		if info, _ := p["info"].(map[string]any); info["error"] != nil {
			t.Fatalf("the next turn's stream shows the refusal: %v", info["error"])
		}
	}
	if h.visible(id, "UnknownError") {
		t.Fatal("the next turn's view shows the refusal")
	}
}

// An answer too large to publish is refused before Claude sees it, so the
// question can still be answered and is recorded once.
func TestOversizedAnswerIsRefusedBeforeDelivery(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	h, got := promptHarness(t, writeFixture(t, fmt.Sprintf(`{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"control_request","request_id":"q1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Which?","header":"H","options":[{"label":"A"},{"label":"B"}],"multiSelect":false}]},"tool_use_id":"t1"}}}
{"direction":"stdin","message":{"type":"control_response","response":{"subtype":"success","request_id":"q1"}}}
{"direction":"wait","message":%q}
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false,"result":"done"}}
`, gate)), nil)
	id := h.create(t)
	h.send(t, id, "go")
	var q []platforms.LivePrompt
	waitFor(t, "question", func() bool { q, _ = h.adapter.ListQuestions(t.Context(), id); return len(q) == 1 })
	answer := func(a string) error {
		return h.adapter.RespondQuestion(t.Context(), platforms.RespondQuestionRequest{SessionID: id, RequestID: q[0]["id"].(string), Answers: [][]string{{a}}})
	}
	if err := answer(strings.Repeat("A", providerprotocol.MaxEventBytes)); err == nil || strings.Contains(stdinLog(t), `"control_response"`) {
		t.Fatalf("oversized answer = %v, want it refused without reaching claude", err)
	}
	if err := answer("B"); err != nil {
		t.Fatalf("a smaller answer after the refusal: %v", err)
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "turn idle", func() bool { _, _, n := h.events.get(id); return n == 1 })
	if r := got.props("question.replied"); len(r) != 1 {
		t.Fatalf("recorded %d answers, want 1", len(r))
	}
	if n := strings.Count(stdinLog(t), `"control_response"`); n != 1 {
		t.Fatalf("claude received %d decisions, want 1", n)
	}
	if !drainIdle(t, h) {
		t.Fatal("the supervisor cannot drain")
	}
}
