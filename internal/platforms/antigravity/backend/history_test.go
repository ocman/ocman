package backend

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/db"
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

func TestDelayedHistoryReceiptReplacesLiveIDs(t *testing.T) {
	dir := t.TempDir()
	b, stop := testBackend(t, Options{CLI: filepath.Join(dir, "never-started"), Root: filepath.Join(dir, "managed"), Dir: dir,
		Spool: filepath.Join(dir, "spool"), StateDir: filepath.Join(dir, "state")})
	defer stop()
	view := []messageView{{id: "live-user", role: "user", text: "same prompt"}, {id: "live-answer", role: "assistant", text: "new answer"}}
	s := &session{id: fakeID, dir: dir, status: db.StatusDone, latest: view[1],
		retained: []settledTurn{{prefix: "live", baseline: map[string]bool{}, view: view}}}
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
	if got := matchNative(view, map[string]bool{native.Messages[0].ID: true}, native); got != nil {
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
