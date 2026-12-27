package codexprovider

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/codex/acptest"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// However a turn ends, consumers get one idle edge with its outcome and the
// supervisor lets go of it. An oversized final item is truncated, not lost.
func TestTurnSettlesOnceWhateverItsOutcome(t *testing.T) {
	for name, want := range map[string]db.SessionStatus{
		"success": db.StatusDone, "error": db.StatusError, "cancel": db.StatusInterrupted, "oversized": db.StatusDone,
	} {
		t.Run(name, func(t *testing.T) {
			if name == "cancel" {
				t.Setenv("FAKE_CODEX_ACP_HANG", "1")
			}
			h, path := acpHarness(t)
			if _, _, err := h.b.conn(t.Context()); err != nil {
				t.Fatal(err)
			}
			finished := func() (acptest.State, bool) {
				state := acptest.ReadState(path)
				return state, len(state.Turns) == 1 && state.Turns[0].Status == codexappserver.TurnCompleted
			}
			switch name {
			case "error":
				h.fake().Handle(codexappserver.MethodThreadTurns, func(json.RawMessage) (any, error) {
					state, done := finished()
					if done {
						state.Turns[0].Status = codexappserver.TurnFailed
					}
					return map[string]any{"data": state.Turns}, nil
				})
			case "oversized":
				h.fake().Handle(codexappserver.MethodThreadItems, func(json.RawMessage) (any, error) {
					state, done := finished()
					if done {
						state.Items[len(state.Items)-1].Item.Text = strings.Repeat("x", providerprotocol.MaxEventBytes)
					}
					return map[string]any{"data": state.Items}, nil
				})
			}
			createACP(t, h)
			sendACP(t, h, platforms.SendMessageRequest{Message: "hi"})
			if name == "cancel" {
				h.next("message.part.updated", func(p map[string]any) bool { return part(p)["id"] == "prt_a1" })
				if code := h.call("POST", "/sessions/thr/abort", nil, nil); code != http.StatusNoContent {
					t.Fatal(code)
				}
			}
			h.next("session.idle", nil)
			time.Sleep(200 * time.Millisecond) // a second edge would follow at once
			for len(h.events) > 0 {
				if e := <-h.events; e.Type == "session.idle" {
					t.Fatal("published a second idle edge")
				}
			}
			h.b.mu.Lock()
			status, running := h.b.sessions["thr"].status, h.b.sessions["thr"].running
			h.b.mu.Unlock()
			if status != want || running || h.b.sup.Active("thr") {
				t.Fatalf("status = %s, running = %v, active = %v, want %s and released", status, running, h.b.sup.Active("thr"), want)
			}
			if name == "oversized" && !slices.ContainsFunc(h.b.snapshot("thr"), func(e providerprotocol.Event) bool {
				return strings.Contains(string(e.Properties), "[Codex output truncated]")
			}) {
				t.Fatal("the oversized reply was lost")
			}
		})
	}
}

// A refused content event is not sent again: the turn fails, and its end is
// still published once.
func TestRefusedContentFailsTheTurnOnce(t *testing.T) {
	for name, refuse := range map[string]func(*harness, string) (unseen string){
		// The user message has no session, so the supervisor cannot route it.
		"while seeding": func(h *harness, path string) string {
			h.fake().Handle(codexappserver.MethodThreadItems, func(json.RawMessage) (any, error) {
				h.b.acp.mu.Lock()
				turn := h.b.acp.turns["thr"]
				h.b.acp.mu.Unlock()
				if turn != nil {
					turn.mu.Lock()
					turn.conv.SessionID = ""
					turn.mu.Unlock()
				}
				return map[string]any{"data": acptest.ReadState(path).Items}, nil
			})
			return `"role":"user"`
		},
		// The stored reply has an ID that is too large even in the truncated
		// form. JSON writes each control character as six bytes.
		"at settlement": func(h *harness, path string) string {
			name := strings.Repeat("\x01", 250<<10)
			h.b.mu.Lock()
			s := h.b.sessionLocked("thr")
			s.provider, s.model = name, name
			h.b.mu.Unlock()
			var settling atomic.Bool // settlement alone reads the turns of a new session
			h.fake().Handle(codexappserver.MethodThreadTurns, func(json.RawMessage) (any, error) {
				settling.Store(true)
				return map[string]any{"data": acptest.ReadState(path).Turns}, nil
			})
			h.fake().Handle(codexappserver.MethodThreadItems, func(json.RawMessage) (any, error) {
				items := acptest.ReadState(path).Items
				for i := range items {
					if settling.Load() && items[i].Item.Type != codexappserver.ItemUserMessage {
						items[i].Item.ID = strings.Repeat("\x01", providerprotocol.MaxEventBytes/6)
						break
					}
				}
				return map[string]any{"data": items}, nil
			})
			return `"id":"msg_\u0001`
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, path := acpHarness(t)
			if _, _, err := h.b.conn(t.Context()); err != nil {
				t.Fatal(err)
			}
			createACP(t, h)
			unseen := refuse(h, path)
			sendACP(t, h, platforms.SendMessageRequest{Message: "hi"})
			failed := false
			for idle := false; !idle; {
				select {
				case e := <-h.events:
					failed = failed || e.Type == "session.status" && strings.Contains(string(e.Properties), `"type":"error"`)
					idle = e.Type == "session.idle"
				case <-time.After(10 * time.Second):
					t.Fatal("no idle edge")
				}
			}
			if !failed {
				t.Fatal("the first idle edge came before the error")
			}
			time.Sleep(200 * time.Millisecond) // a retry or a second edge would follow at once
			if len(h.events) > 0 {
				t.Fatalf("%s after the turn ended", (<-h.events).Type)
			}
			reason := false
			for _, e := range h.b.snapshot("thr") {
				if strings.Contains(string(e.Properties), unseen) {
					t.Fatalf("a refused %s reached the view", e.Type)
				}
				reason = reason || strings.Contains(string(e.Properties), "event missing sessionID") || strings.Contains(string(e.Properties), "event exceeds size limit")
			}
			if !reason {
				t.Fatal("the turn did not fail because of the refusal")
			}
			h.b.mu.Lock()
			running := h.b.sessions["thr"].running
			h.b.mu.Unlock()
			if running || h.b.sup.Active("thr") {
				t.Fatal("the failed turn still holds its session")
			}
		})
	}
}

// An answer too large to publish is refused before Codex sees it, so the
// question can still be answered.
func TestOversizedAnswerIsRefusedBeforeDelivery(t *testing.T) {
	t.Setenv("FAKE_CODEX_ACP_QUESTION", "1")
	h, _ := acpHarness(t)
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "hi"})
	path := "/questions/" + h.next("question.asked", nil)["id"].(string) + "/reply"
	huge := platforms.RespondQuestionRequest{Answers: [][]string{{strings.Repeat("a", providerprotocol.MaxEventBytes)}}}
	if code := h.call("POST", path, huge, nil); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized answer = %d", code)
	}
	if code := h.call("POST", path, platforms.RespondQuestionRequest{Answers: [][]string{{"A"}}}, nil); code != http.StatusNoContent {
		t.Fatalf("a smaller answer after the refusal = %d", code)
	}
	h.next("question.replied", nil)
	h.next("session.idle", nil)
}
