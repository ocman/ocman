package codexprovider

import (
	"encoding/json"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
	"github.com/ocman/ocman/internal/platforms/codex/appserver/codextest"
)

// changing serves a thread whose history moves during the first changes
// snapshots, as one whose rollout is still being written does.
func changing(changes int) func(*codextest.Server) {
	return func(s *codextest.Server) {
		reads := 0
		s.Handle(codexappserver.MethodThreadRead, func(json.RawMessage) (any, error) {
			th := thread("thr")
			// Each snapshot reads the thread before and after its content.
			th["updatedAt"] = 10 + min(reads, 2*changes)
			reads++
			return map[string]any{"thread": th}, nil
		})
		s.Handle(codexappserver.MethodThreadTurns, func(json.RawMessage) (any, error) {
			return map[string]any{"data": []any{map[string]any{"id": "turn", "status": "completed", "startedAt": 1, "completedAt": 2}}}, nil
		})
		s.Handle(codexappserver.MethodThreadItems, func(json.RawMessage) (any, error) {
			return map[string]any{"data": []any{
				map[string]any{"turnId": "turn", "startedAtMs": 1000, "item": map[string]any{"id": "u", "type": "userMessage", "content": []any{map[string]any{"type": "text", "text": "hi"}}}},
				map[string]any{"turnId": "turn", "startedAtMs": 1500, "completedAtMs": 2000, "item": map[string]any{"id": "a", "type": "agentMessage", "text": "hello"}},
			}}, nil
		})
	}
}

// A running turn writes its history continuously, so its lifecycle comes from
// the live turn and never from a full history read.
func TestLifecycleOfRunningTurnReadsNoHistory(t *testing.T) {
	h := newHarness(t, changing(1000))
	h.start("thr")
	var life platforms.SessionLifecycle
	if code := h.call("GET", "/sessions/thr/lifecycle", nil, &life); code != 200 || life != (platforms.SessionLifecycle{Status: db.StatusBusy}) {
		t.Fatalf("before the first message: %d %+v", code, life)
	}
	for _, info := range []map[string]any{
		{"id": "msg_u", "sessionID": "thr", "role": "user", "time": map[string]any{"created": 5}},
		{"id": "msg_a", "sessionID": "thr", "role": "assistant", "time": map[string]any{"created": 7}},
	} {
		if err := h.b.publishMessage("thr", info, []map[string]any{{"id": "prt" + info["id"].(string), "messageID": info["id"], "sessionID": "thr", "type": "text", "text": "x"}}); err != nil {
			t.Fatal(err)
		}
	}
	want := platforms.SessionLifecycle{Status: db.StatusBusy, LatestMessageID: "msg_a", LatestMessageCreated: 7, LatestMessageRole: "assistant"}
	if code := h.call("GET", "/sessions/thr/lifecycle", nil, &life); code != 200 || life != want {
		t.Fatalf("%d %+v, want %+v", code, life, want)
	}
	if fake := h.fake(); fake != nil {
		t.Fatalf("read native history of a running turn: %+v", fake.Calls())
	}
}

// The last writes of a turn can land just after it settles.
func TestLifecycleRetriesHistoryThatMoved(t *testing.T) {
	for _, tc := range []struct{ changes, code int }{{0, 200}, {2, 200}, {1000, 500}} {
		h := newHarness(t, changing(tc.changes))
		var life platforms.SessionLifecycle
		code := h.call("GET", "/sessions/thr/lifecycle", nil, &life)
		if code != tc.code {
			t.Fatalf("%d changes: code %d, want %d", tc.changes, code, tc.code)
		}
		if code == 200 && (life.Status != db.StatusWaiting || life.LatestMessageID != "msg_a" || life.LatestMessageRole != "assistant") {
			t.Fatalf("%d changes: %+v", tc.changes, life)
		}
	}
}
