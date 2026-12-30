package codexprovider

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/codex/acptest"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
)

// goalHarness runs a thread whose goal makes Codex start turns itself. Those
// turns have no user message, and codex-acp marks them only by thread status.
type goalHarness struct {
	*harness
	t     *testing.T
	path  string
	turns atomic.Pointer[[]codexappserver.Turn]
	items atomic.Pointer[[]codexappserver.ItemEntry]
}

func newGoalHarness(t *testing.T) *goalHarness {
	t.Helper()
	h, path := acpHarness(t)
	g := &goalHarness{harness: h, t: t, path: path}
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "/goal ship it"})
	g.idle()
	state := acptest.ReadState(path)
	g.turns.Store(&state.Turns)
	g.items.Store(&state.Items)
	h.fake().Handle(codexappserver.MethodThreadTurns, func(json.RawMessage) (any, error) {
		return map[string]any{"data": *g.turns.Load()}, nil
	})
	h.fake().Handle(codexappserver.MethodThreadItems, func(json.RawMessage) (any, error) {
		return map[string]any{"data": *g.items.Load()}, nil
	})
	return g
}

func (g *goalHarness) update(update map[string]any) {
	g.t.Helper()
	if _, err := g.b.acp.client.CallExtension(g.t.Context(), "_test/notify", map[string]any{"sessionId": "thr", "update": update}); err != nil {
		g.t.Fatal(err)
	}
}

func (g *goalHarness) status(status string) {
	g.t.Helper()
	g.update(map[string]any{"sessionUpdate": "session_info_update", "_meta": map[string]any{"codex": map[string]any{"threadStatus": map[string]any{"type": status}}}})
}

func (g *goalHarness) text(item, text string) {
	g.t.Helper()
	g.update(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": item, "content": map[string]any{"type": "text", "text": text}})
}

// store adds a finished native turn holding an unreported reasoning item and a reply.
func (g *goalHarness) store(id, reply, text string, status string) {
	ts := time.Now().UnixMilli()
	items := append(slices.Clone(*g.items.Load()),
		codexappserver.ItemEntry{TurnID: id, StartedAtMs: ts, Item: codexappserver.Item{ID: "why-" + reply, Type: "reasoning", Summary: []string{"thinking"}, StartedAtMs: ts, CompletedAtMs: ts}},
		codexappserver.ItemEntry{TurnID: id, StartedAtMs: ts, Item: codexappserver.Item{ID: reply, Type: "agentMessage", Text: text, StartedAtMs: ts, CompletedAtMs: ts}})
	turns := append(slices.Clone(*g.turns.Load()), codexappserver.Turn{ID: id, Status: status, StartedAt: ts / 1000, CompletedAt: ts / 1000})
	g.items.Store(&items)
	g.turns.Store(&turns)
}

func (g *goalHarness) busy() {
	g.t.Helper()
	g.next("session.status", func(p map[string]any) bool {
		status, _ := p["status"].(map[string]any)
		return p["sessionID"] == "thr" && status["type"] == "busy"
	})
}

func (g *goalHarness) idle() {
	g.t.Helper()
	g.next("session.idle", func(p map[string]any) bool { return p["sessionID"] == "thr" })
}

func (g *goalHarness) delta(want string) {
	g.t.Helper()
	g.next("message.part.updated", func(p map[string]any) bool {
		part, _ := p["part"].(map[string]any)
		return part["text"] == want
	})
}

func (g *goalHarness) rootStatus() db.SessionStatus {
	for _, row := range g.b.runtime("") {
		if row.ID == "thr" {
			return row.Status
		}
	}
	return ""
}

func TestACPGoalTurnRunsLikeAnyOther(t *testing.T) {
	g := newGoalHarness(t)
	g.status("active")
	g.busy()
	g.text("g1", "Working")
	g.delta("Working")
	g.store("goal-1", "g1", "Working on it", codexappserver.TurnCompleted)
	g.status("idle")
	// Native history groups the reply under a reasoning item ACP never sent.
	removed := g.next("message.removed", nil)
	if removed["messageID"] == removed["replacementID"] || removed["replacementID"] == "" {
		t.Fatalf("removed = %v", removed)
	}
	g.idle()
	if status := g.rootStatus(); status != db.StatusDone {
		t.Fatalf("status = %q", status)
	}
	g.b.mu.Lock()
	defer g.b.mu.Unlock()
	for _, entry := range g.b.sessionLocked("thr").view {
		if entry.key == "m:"+removed["messageID"].(string) {
			t.Fatal("a replayed view still holds the replaced message")
		}
	}
}

func TestACPGoalTurnCanBeStopped(t *testing.T) {
	g := newGoalHarness(t)
	g.status("active")
	g.busy()
	g.text("g1", "Work")
	if code := g.call(http.MethodPost, "/sessions/thr/abort", nil, nil); code >= 300 {
		t.Fatal(code)
	}
	waitCancelled(t, g.path, "thr")
	// Codex does not store the reply it cut off; never wait for it.
	stopped := time.Now()
	g.status("idle")
	g.idle()
	if waited := time.Since(stopped); waited >= autonomousReconcileTimeout {
		t.Fatalf("a stopped turn stayed busy for %v", waited)
	}
	if status := g.rootStatus(); status != db.StatusInterrupted {
		t.Fatalf("status = %q", status)
	}
}

func TestACPGoalTurnAsksOcman(t *testing.T) {
	g := newGoalHarness(t)
	g.status("active")
	g.busy()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = g.b.acp.permission(ctx, acp.RequestPermissionRequest{SessionId: "thr", ToolCall: acp.ToolCallUpdate{ToolCallId: "goal-tool"}})
	}()
	g.next("permission.asked", func(p map[string]any) bool { return p["sessionID"] == "thr" })
	cancel()
	<-done
}

// Codex starts the next goal turn while ocman still reads the previous one.
func TestACPGoalTurnsFollowEachOther(t *testing.T) {
	g := newGoalHarness(t)
	g.status("active")
	g.busy()
	g.text("g1", "First")
	g.delta("First")
	g.status("idle")
	g.status("active")
	g.text("g2", "Second")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = g.b.acp.permission(ctx, acp.RequestPermissionRequest{SessionId: "thr", ToolCall: acp.ToolCallUpdate{ToolCallId: "goal-tool"}})
	}()
	g.store("goal-1", "g1", "First done", codexappserver.TurnCompleted)
	g.store("goal-2", "g2", "Second done", codexappserver.TurnCompleted)
	g.delta("First done")
	g.idle()
	g.busy()
	g.next("permission.asked", func(p map[string]any) bool { return p["sessionID"] == "thr" })
	cancel()
	<-done
	g.status("idle")
	g.delta("Second done")
	g.idle()
}

func TestACPGoalTurnEndsWithItsConnection(t *testing.T) {
	g := newGoalHarness(t)
	g.status("active")
	g.busy()
	if err := g.b.acp.client.Close(); err != nil {
		t.Fatal(err)
	}
	g.idle()
	if status := g.rootStatus(); status != db.StatusInterrupted {
		t.Fatalf("status = %q", status)
	}
}

// A thread error is as final as an idle thread.
func TestACPGoalTurnEndsOnThreadError(t *testing.T) {
	g := newGoalHarness(t)
	g.status("active")
	g.busy()
	g.status("systemError")
	g.idle()
	if status := g.rootStatus(); status != db.StatusError {
		t.Fatalf("status = %q", status)
	}
}

func TestACPGoalTurnReportsUnreadableHistory(t *testing.T) {
	g := newGoalHarness(t)
	g.status("active")
	g.busy()
	g.text("g1", "Work")
	g.delta("Work")
	g.fake().Handle(codexappserver.MethodThreadItems, func(json.RawMessage) (any, error) {
		return nil, &codexappserver.RPCError{Code: -32603, Message: "history is unreadable"}
	})
	g.status("idle")
	g.idle()
	if status := g.rootStatus(); status != db.StatusError {
		t.Fatalf("status = %q", status)
	}
}

// The prompt's response can arrive long after the next turn began. That turn
// must still be admitted once the prompt settles.
func TestACPGoalTurnSurvivesALatePromptResponse(t *testing.T) {
	t.Setenv("FAKE_CODEX_ACP_HANG", "1")
	h, path := acpHarness(t)
	g := &goalHarness{harness: h, t: t, path: path}
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "/goal ship it"})
	g.busy()
	g.status("idle")
	g.status("active")
	time.Sleep(2 * promptReturnGrace) // the grace lapses first
	g.text("g2", "Early")
	g.delta("Early")
	if err := g.b.acp.client.Cancel(t.Context(), "thr"); err != nil { // releases the fake's response
		t.Fatal(err)
	}
	g.idle()
	g.busy()
	g.status("idle")
	g.idle()
}

func TestACPMessageDuringGoalTurnJoinsIt(t *testing.T) {
	g := newGoalHarness(t)
	g.status("active")
	g.busy()
	sendACP(t, g.harness, platforms.SendMessageRequest{Message: "also this"})
	calls := acptest.ReadState(g.path).Calls
	if !slices.Contains(calls, "_session/steering") {
		t.Fatalf("calls = %v", calls)
	}
	// A prompt that loses the race for the session never takes the turn over.
	if ready, err := g.b.acp.admit("thr", &acpTurn{}); ready || err != nil {
		t.Fatalf("admit = %v %v", ready, err)
	}
	g.status("idle")
	g.idle()
}

// The thread can report the next turn before the prompt's response arrives.
func TestACPUpdatesWaitForThePromptToReturn(t *testing.T) {
	a := &acpExecution{turns: map[string]*acpTurn{"thr": {}}, held: map[string]*heldUpdates{}}
	note := func(status string) acp.SessionNotification {
		var p acp.SessionNotification
		raw := `{"sessionId":"thr","update":{"sessionUpdate":"session_info_update","_meta":{"codex":{"threadStatus":{"type":"` + status + `"}}}}}`
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a.childChanged = make(chan struct{})
	for _, status := range []string{"active", "idle"} {
		if err := a.update(t.Context(), note(status)); err != nil || a.held["thr"] != nil {
			t.Fatalf("held the prompt's own %s status: %v", status, err)
		}
	}
	if !a.heldBack(note("active")) {
		t.Fatal("gave the prompt's turn an update of the next one")
	}
}

func TestACPStopReachesSubagents(t *testing.T) {
	for _, tc := range []struct{ name, stop, want string }{
		{"subagent", "child", "thr:subagent:child"},
		{"root whose own turn ended", "thr", "thr"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, path, notify := subagentHarness(t)
			notify("thr", "thr:subagent:child", "running")
			if err := h.b.acp.abort(t.Context(), tc.stop); err != nil {
				t.Fatal(err)
			}
			waitCancelled(t, path, tc.want)
			notify("thr", "thr:subagent:child", "idle")
			if err := h.b.acp.abort(t.Context(), tc.stop); err != nil {
				t.Fatal(err)
			}
			notify("thr", "thr:subagent:child", "idle") // orders the check after a stray cancel
			if got := acptest.ReadState(path).Cancelled; len(got) != 1 {
				t.Fatalf("stopping an ended session cancelled %v", got)
			}
		})
	}
}

func waitCancelled(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !slices.Contains(acptest.ReadState(path).Cancelled, want) {
		if time.Now().After(deadline) {
			t.Fatalf("cancelled %v, want %q", acptest.ReadState(path).Cancelled, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
