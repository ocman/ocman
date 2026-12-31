package acpbackend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func nativeSnapshot(id, userText, answer string) *db.HistorySnapshot {
	messages := []db.Message{
		{ID: id + ":step:3", SessionID: id, TimeCreated: 1, Data: json.RawMessage(`{"role":"user","time":{"created":1}}`)},
		{ID: id + ":step:4", SessionID: id, TimeCreated: 2, Data: json.RawMessage(`{"role":"assistant","time":{"created":2,"completed":3},"finish":"stop"}`)},
	}
	snapshot := &db.HistorySnapshot{Messages: messages, Partial: true}
	for i, text := range []string{userText, answer} {
		m := messages[i]
		data, _ := json.Marshal(map[string]string{"type": "text", "text": text})
		snapshot.Parts = append(snapshot.Parts, db.Part{ID: m.ID + ":text", MessageID: m.ID, SessionID: id, Data: data})
	}
	return snapshot
}

func TestHistoryReceiptArrivingBeforeIdle(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, &created)
	if created.ID != fakeID {
		t.Fatalf("created = %+v", created)
	}
	s := b.get(fakeID)
	path := "/sessions/" + fakeID
	native := nativeSnapshot(fakeID, "ask", "first second")
	history := &historyResult{} // Empty baseline at admission; native history appears during the turn.
	b.history = history
	call(t, b, http.MethodPost, path+"/send", `{"Message":"ask"}`, 204, nil)
	permission := waitPrompt(t, b, false)["id"].(string)
	call(t, b, http.MethodPost, "/permissions/"+permission+"/reply", `{"Reply":"once"}`, 204, nil)
	question := waitPrompt(t, b, true)["id"].(string)
	waitChunks(t, b)
	history.snapshot.Store(native)
	// Commit happens while ACP is blocked waiting for the answer. When idle
	// reaches the owner, it should already be possible to acknowledge replay.
	data, err := json.Marshal(HistoryConfirmation(native))
	if err != nil {
		t.Fatal(err)
	}
	before := len(replay(t, b))
	call(t, b, http.MethodPost, path+"/history-confirmed", string(data), 204, nil)
	var replacements []string
	for _, ev := range replay(t, b)[before:] {
		if ev.Type == "message.removed" {
			var p struct{ ReplacementID string }
			if err := json.Unmarshal(ev.Properties, &p); err != nil {
				t.Fatal(err)
			}
			replacements = append(replacements, p.ReplacementID)
		}
	}
	if !slices.Equal(replacements, []string{native.Messages[0].ID, native.Messages[1].ID}) {
		t.Errorf("subscriber lost content before idle: replacements %q", replacements)
	}
	events, err := b.snapshot(t.Context(), fakeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Type != "message.updated" {
			continue
		}
		var p struct{ Info struct{ ID, Role string } }
		if err := json.Unmarshal(ev.Properties, &p); err != nil {
			t.Fatal(err)
		}
		if p.Info.ID != native.Messages[0].ID && p.Info.ID != native.Messages[1].ID {
			t.Errorf("duplicate %s while busy: stored history plus live %s", p.Info.Role, p.Info.ID)
		}
	}
	call(t, b, http.MethodPost, "/questions/"+question+"/reply", `{"Answers":[["true"]]}`, 204, nil)
	waitStatus(t, b, db.StatusDone)
	if lifecycle := b.lifecycle(s); lifecycle.LatestMessageID != native.Messages[1].ID || lifecycle.LatestMessageCreated != 2 {
		t.Fatalf("settled lifecycle = %+v", lifecycle)
	}
	var removed, nativeUpserts []string
	for _, ev := range replay(t, b) {
		switch ev.Type {
		case "message.removed":
			var p struct{ MessageID string }
			if err := json.Unmarshal(ev.Properties, &p); err != nil {
				t.Fatal(err)
			}
			removed = append(removed, p.MessageID)
		case "message.updated":
			var p struct{ Info struct{ ID string } }
			if err := json.Unmarshal(ev.Properties, &p); err != nil {
				t.Fatal(err)
			}
			if p.Info.ID == native.Messages[0].ID || p.Info.ID == native.Messages[1].ID {
				nativeUpserts = append(nativeUpserts, p.Info.ID)
			}
		}
	}
	if len(removed) != 2 || !slices.Equal(nativeUpserts, []string{native.Messages[0].ID, native.Messages[1].ID}) {
		t.Fatalf("native reconciliation removed %v and upserted %v", removed, nativeUpserts)
	}
	var snapshot providerprotocol.Snapshot
	call(t, b, http.MethodGet, path+"/snapshot", "", 200, &snapshot)
	call(t, b, http.MethodPost, path+"/ack", fmt.Sprintf(`{"sequence":%d}`, snapshot.Cursor), 204, nil)
}

type historyResult struct {
	snapshot atomic.Pointer[db.HistorySnapshot]
	err      error
}

func (h *historyResult) HistorySnapshot(context.Context, string) (*db.HistorySnapshot, error) {
	return h.snapshot.Load(), h.err
}

func TestUnreadableHistoryDoesNotAuthorizeMatchingOldTurns(t *testing.T) {
	b, stop := testBackend(t, testOptions(t))
	t.Cleanup(stop)
	s := &session{id: fakeID, fresh: true}
	b.history = &historyResult{err: errors.New("native transcript temporarily unavailable")}
	if got := b.historyBaseline(t.Context(), s); got != (baseline{known: true}) {
		t.Fatalf("a new allocation should have an empty history, got %+v", got)
	}
	s.fresh = false
	unknown := b.historyBaseline(t.Context(), s)
	if unknown.known {
		t.Fatalf("an unreadable prior transcript is not empty history, got %+v", unknown)
	}
	native := nativeSnapshot(fakeID, "old prompt", "old answer")
	b.history = &testHistory{snapshot: native}
	s.status = db.StatusDone
	s.view = []messageView{{id: "new-user", role: "user", text: "old prompt"}, {id: "new-answer", role: "assistant", text: "old answer"}}
	events, view := b.settledView(s, &turn{baseline: unknown}, acp.StopReasonEndTurn, false)
	if len(view) != 2 || view[1].id != "new-answer" || view[1].native || view[1].completed == 0 || len(events) != 1 || events[0].Type != "message.updated" {
		t.Fatalf("unreadable baseline should settle with live IDs and no removals: %+v, %+v", view, events)
	}
	s.latest = view[1]
	s.retained = []settledTurn{{baseline: unknown, view: view, settled: time.Now()}}
	if err := b.confirmHistory(t.Context(), s, HistoryConfirmation(native)); err != nil {
		t.Fatal(err)
	}
	if b.canAck(s) || s.latest.id != "new-answer" {
		t.Fatalf("receipt for the old IDs reclaimed a new turn: %+v", s.latest)
	}
}

func TestDelayedHistoryReceiptReplacesLiveIDs(t *testing.T) {
	dir := t.TempDir()
	b, stop := testBackend(t, Options{Agent: agyAgent(), CLI: filepath.Join(dir, "never-started"), Root: filepath.Join(dir, "managed"), Dir: dir,
		Spool: filepath.Join(dir, "spool"), StateDir: filepath.Join(dir, "state")})
	defer stop()
	view := []messageView{{id: "live-user", role: "user", text: "same prompt"}, {id: "live-answer", role: "assistant", text: "new answer"}}
	s := &session{id: fakeID, dir: dir, status: db.StatusDone, latest: view[1],
		retained: []settledTurn{{prefix: "live", baseline: baseline{known: true}, view: view, settled: time.Now()}}}
	b.sessions[fakeID] = s
	if err := b.sup.BeginTurn(fakeID, nil); err != nil {
		t.Fatal(err)
	}
	if err := b.sup.Publish(event("session.idle", map[string]any{"sessionID": fakeID}), nil); err != nil {
		t.Fatal(err)
	}
	path := "/sessions/" + fakeID
	var snapshot providerprotocol.Snapshot
	call(t, b, http.MethodGet, path+"/snapshot", "", 200, &snapshot)
	ackBody := fmt.Sprintf(`{"sequence":%d}`, snapshot.Cursor)
	native := nativeSnapshot(fakeID, "same prompt", "new answer")
	b.history = &testHistory{snapshot: native}
	if got := locate(native, []settledTurn{{baseline: baseline{after: native.Messages[0].ID, known: true}, view: view}})[0]; got != nil {
		t.Fatalf("matched a turn without its user step: %+v", got)
	}
	if err := b.confirmHistory(t.Context(), s, HistoryConfirmation(nativeSnapshot(fakeID, "same prompt", "stale answer"))); err != nil {
		t.Fatal(err)
	}
	call(t, b, http.MethodPost, path+"/ack", ackBody, 409, nil)
	if err := b.confirmHistory(t.Context(), s, providerprotocol.HistoryConfirmation{}); err != nil {
		t.Fatal(err)
	}
	call(t, b, http.MethodPost, path+"/ack", ackBody, 409, nil)
	if err := b.confirmHistory(t.Context(), s, HistoryConfirmation(native)); err != nil {
		t.Fatal(err)
	}
	call(t, b, http.MethodPost, path+"/ack", ackBody, 204, nil)
	if got := b.lifecycle(s).LatestMessageID; got != native.Messages[1].ID {
		t.Fatalf("latest message %q", got)
	}
}
