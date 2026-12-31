package acpbackend

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

type stepHistory struct {
	calls atomic.Int32
	first *db.HistorySnapshot
	next  *db.HistorySnapshot
}

func (h *stepHistory) HistorySnapshot(context.Context, string) (*db.HistorySnapshot, error) {
	if h.calls.Add(1) == 1 {
		return h.first, nil
	}
	return h.next, nil
}

func TestSendWithImagesAndWhitespaceNormalization(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	defer stop()

	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, &created)
	path := "/sessions/" + created.ID

	// Reject malformed image URLs with 400.
	call(t, b, http.MethodPost, path+"/send", `{"Message":"look","Images":[{"URL":"https://example.com/a.png"}]}`, 400, nil)
	call(t, b, http.MethodPost, path+"/send", `{"Message":"look","Images":[{"URL":"data:text/plain;base64,AA"}]}`, 400, nil)
	call(t, b, http.MethodPost, path+"/send", `{"Message":"look","Images":[{"URL":"data:image/png;base64,"}]}`, 400, nil)

	const pngURL = "data:image/png;base64,iVBORw0KGgo="
	const jpgURL = "data:image/jpeg;base64,/9j/4AAQ"

	textOnlyReceiptSnap := &db.HistorySnapshot{
		Session: db.Session{ID: created.ID},
		Messages: []db.Message{
			{ID: "u1", SessionID: created.ID, TimeCreated: 1, Data: json.RawMessage(`{"role":"user","time":{"created":1}}`)},
			{ID: "a1", SessionID: created.ID, TimeCreated: 2, Data: json.RawMessage(`{"role":"assistant","time":{"created":2,"completed":3},"finish":"stop"}`)},
		},
		Parts: []db.Part{
			{ID: "u1:text", MessageID: "u1", SessionID: created.ID, Data: json.RawMessage(`{"type":"text","text":"describe this"}`)},
			{ID: "a1:text", MessageID: "a1", SessionID: created.ID, Data: json.RawMessage(`{"type":"text","text":"first second"}`)},
		},
	}
	nativeTurn1 := &db.HistorySnapshot{
		Session:  db.Session{ID: created.ID},
		Messages: textOnlyReceiptSnap.Messages,
		Parts: append(append([]db.Part(nil), textOnlyReceiptSnap.Parts...),
			db.Part{ID: "u1:image:0", MessageID: "u1", SessionID: created.ID, Data: json.RawMessage(`{"type":"file","mime":"image/png","url":"` + pngURL + `"}`)},
		),
	}
	b.history = &testHistory{snapshot: nativeTurn1}

	// 1. Send text + image: settles against native u1 with its image part.
	call(t, b, http.MethodPost, path+"/send", `{"Message":"describe this","Images":[{"URL":"`+pngURL+`","Mime":"image/png"}]}`, 204, nil)
	waitStatus(t, b, db.StatusDone)
	var snapshot providerprotocol.Snapshot
	call(t, b, http.MethodGet, path+"/snapshot", "", 200, &snapshot)
	raw, _ := json.Marshal(snapshot)
	if !strings.Contains(string(raw), `"id":"u1:image:0"`) || !strings.Contains(string(raw), pngURL) {
		t.Fatalf("settled snapshot missing native image part: %s", raw)
	}
	// A text-only ingestion receipt must not release the image turn.
	confirmTextOnly, _ := json.Marshal(HistoryConfirmation(textOnlyReceiptSnap))
	call(t, b, http.MethodPost, path+"/history-confirmed", string(confirmTextOnly), 204, nil)
	call(t, b, http.MethodPost, path+"/ack", `{"sequence":`+itoa(snapshot.Cursor)+`}`, 409, nil)

	// Confirming the full native snapshot (with image part) releases it.
	confirmFull, _ := json.Marshal(HistoryConfirmation(nativeTurn1))
	call(t, b, http.MethodPost, path+"/history-confirmed", string(confirmFull), 204, nil)
	call(t, b, http.MethodPost, path+"/ack", `{"sequence":`+itoa(snapshot.Cursor)+`}`, 204, nil)

	// 2. Send whitespace-only text + image: normalized to empty text, reconciles
	// cleanly against the native image-only user step and assistant reply.
	nativeTurn2 := &db.HistorySnapshot{
		Session: db.Session{ID: created.ID},
		Messages: append(append([]db.Message(nil), nativeTurn1.Messages...),
			db.Message{ID: "u2", SessionID: created.ID, TimeCreated: 4, Data: json.RawMessage(`{"role":"user","time":{"created":4}}`)},
			db.Message{ID: "a2", SessionID: created.ID, TimeCreated: 5, Data: json.RawMessage(`{"role":"assistant","time":{"created":5,"completed":6},"finish":"stop"}`)},
		),
		Parts: append(append([]db.Part(nil), nativeTurn1.Parts...),
			db.Part{ID: "u2:image:0", MessageID: "u2", SessionID: created.ID, Data: json.RawMessage(`{"type":"file","mime":"image/jpeg","url":"` + jpgURL + `"}`)},
			db.Part{ID: "a2:text", MessageID: "a2", SessionID: created.ID, Data: json.RawMessage(`{"type":"text","text":"first second"}`)},
		),
	}
	b.history = &stepHistory{first: nativeTurn1, next: nativeTurn2}
	call(t, b, http.MethodPost, path+"/send", `{"Message":"   \n\t ","Images":[{"URL":"`+jpgURL+`"}]}`, 204, nil)
	waitStatus(t, b, db.StatusDone)

	call(t, b, http.MethodGet, path+"/snapshot", "", 200, &snapshot)
	confirmTurn2, _ := json.Marshal(HistoryConfirmation(nativeTurn2))
	call(t, b, http.MethodPost, path+"/history-confirmed", string(confirmTurn2), 204, nil)
	call(t, b, http.MethodPost, path+"/ack", `{"sequence":`+itoa(snapshot.Cursor)+`}`, 204, nil)
}

func TestSendImagesUnsupportedWhenAgentLacksImageCapability(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	t.Setenv("OCMAN_FAKE_AGY_NO_IMAGES", "1")
	b, stop := testBackend(t, opts)
	defer stop()

	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, &created)
	call(t, b, http.MethodPost, "/sessions/"+created.ID+"/send", `{"Message":"look","Images":[{"URL":"data:image/png;base64,AA"}]}`, 501, nil)
}

func TestMixedSizeImagesPreserveOriginalPartIndicesOnConfirmation(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	defer stop()

	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, &created)
	path := "/sessions/" + created.ID

	huge := "data:image/png;base64," + strings.Repeat("A", maxLiveImageBytes+1024)
	small := "data:image/png;base64,iVBORw0KGgo="
	payload, err := json.Marshal(platforms.SendMessageRequest{
		Message: "mixed",
		Images: []platforms.ImageAttachment{
			{URL: huge, Mime: "image/png"},
			{URL: small, Mime: "image/png"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	native := &db.HistorySnapshot{
		Session: db.Session{ID: created.ID},
		Messages: []db.Message{
			{ID: "u1", SessionID: created.ID, TimeCreated: 1, Data: json.RawMessage(`{"role":"user","time":{"created":1}}`)},
			{ID: "a1", SessionID: created.ID, TimeCreated: 2, Data: json.RawMessage(`{"role":"assistant","time":{"created":2,"completed":3},"finish":"stop"}`)},
		},
		Parts: []db.Part{
			{ID: "u1:text", MessageID: "u1", SessionID: created.ID, Data: json.RawMessage(`{"type":"text","text":"mixed"}`)},
			{ID: "u1:image:0", MessageID: "u1", SessionID: created.ID, Data: json.RawMessage(`{"type":"file","mime":"image/png","url":"` + huge + `"}`)},
			{ID: "u1:image:1", MessageID: "u1", SessionID: created.ID, Data: json.RawMessage(`{"type":"file","mime":"image/png","url":"` + small + `"}`)},
			{ID: "a1:text", MessageID: "a1", SessionID: created.ID, Data: json.RawMessage(`{"type":"text","text":"first second"}`)},
		},
	}
	b.history = &testHistory{snapshot: native}
	call(t, b, http.MethodPost, path+"/send", string(payload), 204, nil)
	waitStatus(t, b, db.StatusDone)

	var snapshot providerprotocol.Snapshot
	call(t, b, http.MethodGet, path+"/snapshot", "", 200, &snapshot)
	raw, _ := json.Marshal(snapshot)
	if !strings.Contains(string(raw), `"id":"u1:image:1"`) || strings.Contains(string(raw), `"id":"u1:image:0"`) {
		t.Fatalf("expected live snapshot to keep original index 1 (not compacted 0): %s", raw)
	}

	confirmBody, _ := json.Marshal(HistoryConfirmation(native))
	call(t, b, http.MethodPost, path+"/history-confirmed", string(confirmBody), 204, nil)
	call(t, b, http.MethodPost, path+"/ack", `{"sequence":`+itoa(snapshot.Cursor)+`}`, 204, nil)
}

func itoa(v uint64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
