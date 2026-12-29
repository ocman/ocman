package backend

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

func TestSendWithImagesPreservesAttachmentsAcrossSettlementAndReload(t *testing.T) {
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

	// Native transcript.jsonl only stores text for user inputs (no image parts).
	nativeTurn1 := &db.HistorySnapshot{
		Session: db.Session{ID: created.ID},
		Version: "v1",
		Messages: []db.Message{
			{ID: "u1", SessionID: created.ID, TimeCreated: 1, Data: json.RawMessage(`{"role":"user","time":{"created":1}}`)},
			{ID: "a1", SessionID: created.ID, TimeCreated: 2, Data: json.RawMessage(`{"role":"assistant","time":{"created":2,"completed":3},"finish":"stop"}`)},
		},
		Parts: []db.Part{
			{ID: "u1:text", MessageID: "u1", SessionID: created.ID, Data: json.RawMessage(`{"type":"text","text":"describe this"}`)},
			{ID: "a1:text", MessageID: "a1", SessionID: created.ID, Data: json.RawMessage(`{"type":"text","text":"first second"}`)},
		},
	}
	b.history = &testHistory{snapshot: nativeTurn1}

	// 1. Send text + image: settlement must keep the image attached to native u1.
	call(t, b, http.MethodPost, path+"/send", `{"Message":"describe this","Images":[{"URL":"`+pngURL+`","Mime":"image/png"}]}`, 204, nil)
	waitStatus(t, b, db.StatusDone)
	var snapshot providerprotocol.Snapshot
	call(t, b, http.MethodGet, path+"/snapshot", "", 200, &snapshot)
	raw, _ := json.Marshal(snapshot)
	if !strings.Contains(string(raw), `"id":"u1:image:0"`) || !strings.Contains(string(raw), pngURL) {
		t.Fatalf("settled snapshot dropped image from native user message: %s", raw)
	}
	// A text-only ingestion receipt must not release the image turn.
	confirmBody, _ := json.Marshal(HistoryConfirmation(nativeTurn1))
	call(t, b, http.MethodPost, path+"/history-confirmed", string(confirmBody), 204, nil)
	call(t, b, http.MethodPost, path+"/ack", `{"sequence":`+itoa(snapshot.Cursor)+`}`, 409, nil)

	// Confirming the merged snapshot (as ingestion does on reload) releases it.
	mergedTurn1, err := MergePromptImages(opts.StateDir, opts.Root, created.ID, nativeTurn1)
	if err != nil {
		t.Fatal(err)
	}
	if mergedTurn1.Version == nativeTurn1.Version || PromptImagesVersion(opts.StateDir, opts.Root, created.ID) == "" {
		t.Fatalf("expected sidecar image version suffix, got %q vs %q", mergedTurn1.Version, nativeTurn1.Version)
	}
	confirmMerged, _ := json.Marshal(HistoryConfirmation(mergedTurn1))
	call(t, b, http.MethodPost, path+"/history-confirmed", string(confirmMerged), 204, nil)
	call(t, b, http.MethodPost, path+"/ack", `{"sequence":`+itoa(snapshot.Cursor)+`}`, 204, nil)

	// 2. Send whitespace-only text + image: normalized to empty text, reconciles
	// cleanly against native assistant reply and preserves the user image message.
	nativeTurn2 := &db.HistorySnapshot{
		Session: db.Session{ID: created.ID},
		Version: "v2",
		Messages: []db.Message{
			nativeTurn1.Messages[0],
			nativeTurn1.Messages[1],
			{ID: "a2", SessionID: created.ID, TimeCreated: 4, Data: json.RawMessage(`{"role":"assistant","time":{"created":4,"completed":5},"finish":"stop"}`)},
		},
		Parts: []db.Part{
			nativeTurn1.Parts[0],
			nativeTurn1.Parts[1],
			{ID: "a2:text", MessageID: "a2", SessionID: created.ID, Data: json.RawMessage(`{"type":"text","text":"first second"}`)},
		},
	}
	// Before Turn 2 starts, native history ends at a1; once the turn settles,
	// native transcript.jsonl has appended a2 (omitting the textless user step).
	b.history = &stepHistory{first: nativeTurn1, next: nativeTurn2}
	call(t, b, http.MethodPost, path+"/send", `{"Message":"   \n\t ","Images":[{"URL":"`+jpgURL+`"}]}`, 204, nil)
	waitStatus(t, b, db.StatusDone)

	mergedTurn2, err := MergePromptImages(opts.StateDir, opts.Root, created.ID, nativeTurn2)
	if err != nil {
		t.Fatal(err)
	}
	if len(mergedTurn2.Messages) != 4 {
		t.Fatalf("reloaded messages = %d, want 4 (u1, a1, synthetic image-only user, a2)", len(mergedTurn2.Messages))
	}
	if mergedTurn2.Messages[2].ID == "a2" || mergedTurn2.Messages[3].ID != "a2" {
		t.Fatalf("synthetic image-only user message not inserted before a2: %+v", mergedTurn2.Messages)
	}
	mergedRaw, _ := json.Marshal(mergedTurn2.Parts)
	if !strings.Contains(string(mergedRaw), pngURL) || !strings.Contains(string(mergedRaw), jpgURL) {
		t.Fatalf("reloaded parts missing images: %s", mergedRaw)
	}

	call(t, b, http.MethodGet, path+"/snapshot", "", 200, &snapshot)
	confirmTurn2, _ := json.Marshal(HistoryConfirmation(mergedTurn2))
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

func TestSendOversizedLiveImageStillDeliversAndPersistsForReload(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	defer stop()

	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, &created)
	path := "/sessions/" + created.ID

	huge := "data:image/png;base64," + strings.Repeat("A", maxLiveImageBytes+1024)
	payload, err := json.Marshal(platforms.SendMessageRequest{
		Message: "big image",
		Images:  []platforms.ImageAttachment{{URL: huge, Mime: "image/png"}},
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
			{ID: "u1:text", MessageID: "u1", SessionID: created.ID, Data: json.RawMessage(`{"type":"text","text":"big image"}`)},
			{ID: "a1:text", MessageID: "a1", SessionID: created.ID, Data: json.RawMessage(`{"type":"text","text":"first second"}`)},
		},
	}
	b.history = &testHistory{snapshot: native}
	call(t, b, http.MethodPost, path+"/send", string(payload), 204, nil)
	waitStatus(t, b, db.StatusDone)

	// Reload snapshot still preserves the oversized image for statev2 even though
	// it was omitted from the live SSE spool.
	merged, err := MergePromptImages(opts.StateDir, opts.Root, created.ID, native)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range merged.Parts {
		if p.ID == "u1:image:0" && strings.Contains(string(p.Data), huge) {
			found = true
		}
	}
	if !found {
		t.Fatal("oversized image missing from reloaded history snapshot")
	}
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

	merged, err := MergePromptImages(opts.StateDir, opts.Root, created.ID, native)
	if err != nil {
		t.Fatal(err)
	}
	confirmBody, _ := json.Marshal(HistoryConfirmation(merged))
	call(t, b, http.MethodPost, path+"/history-confirmed", string(confirmBody), 204, nil)
	call(t, b, http.MethodPost, path+"/ack", `{"sequence":`+itoa(snapshot.Cursor)+`}`, 204, nil)
}

func TestRejectedImagePromptDoesNotPersistSidecar(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	defer stop()

	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, &created)
	path := "/sessions/" + created.ID

	call(t, b, http.MethodPost, path+"/send", `{"Message":"rpc-error","Images":[{"URL":"data:image/png;base64,iVBORw0KGgo="}]}`, 204, nil)
	waitStatus(t, b, db.StatusError)

	if got := PromptImagesVersion(opts.StateDir, opts.Root, created.ID); got != "" {
		t.Fatalf("rejected prompt wrote sidecar image record: %q", got)
	}
}

func TestLaggingIdenticalTextAttachesImageToSecondTurnOnly(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	defer stop()

	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, &created)
	path := "/sessions/" + created.ID

	// Native history lags empty across both turns.
	empty := &db.HistorySnapshot{Session: db.Session{ID: created.ID}}
	b.history = &testHistory{snapshot: empty}

	call(t, b, http.MethodPost, path+"/send", `{"Message":"repeat"}`, 204, nil)
	waitStatus(t, b, db.StatusDone)

	const pngURL = "data:image/png;base64,iVBORw0KGgo="
	call(t, b, http.MethodPost, path+"/send", `{"Message":"repeat","Images":[{"URL":"`+pngURL+`"}]}`, 204, nil)
	waitStatus(t, b, db.StatusDone)

	// Once native history catches up with both turns, the image must attach to u2, not u1.
	caughtUp := &db.HistorySnapshot{
		Session: db.Session{ID: created.ID},
		Messages: []db.Message{
			{ID: "u1", SessionID: created.ID, TimeCreated: 1, Data: json.RawMessage(`{"role":"user","time":{"created":1}}`)},
			{ID: "a1", SessionID: created.ID, TimeCreated: 2, Data: json.RawMessage(`{"role":"assistant","time":{"created":2,"completed":3},"finish":"stop"}`)},
			{ID: "u2", SessionID: created.ID, TimeCreated: 4, Data: json.RawMessage(`{"role":"user","time":{"created":4}}`)},
			{ID: "a2", SessionID: created.ID, TimeCreated: 5, Data: json.RawMessage(`{"role":"assistant","time":{"created":5,"completed":6},"finish":"stop"}`)},
		},
		Parts: []db.Part{
			{ID: "u1:text", MessageID: "u1", SessionID: created.ID, Data: json.RawMessage(`{"type":"text","text":"repeat"}`)},
			{ID: "a1:text", MessageID: "a1", SessionID: created.ID, Data: json.RawMessage(`{"type":"text","text":"first second"}`)},
			{ID: "u2:text", MessageID: "u2", SessionID: created.ID, Data: json.RawMessage(`{"type":"text","text":"repeat"}`)},
			{ID: "a2:text", MessageID: "a2", SessionID: created.ID, Data: json.RawMessage(`{"type":"text","text":"first second"}`)},
		},
	}
	merged, err := MergePromptImages(opts.StateDir, opts.Root, created.ID, caughtUp)
	if err != nil {
		t.Fatal(err)
	}
	var imageParts []string
	for _, p := range merged.Parts {
		if strings.Contains(p.ID, ":image:") {
			imageParts = append(imageParts, p.ID)
		}
	}
	if len(imageParts) != 1 || imageParts[0] != "u2:image:0" {
		t.Fatalf("image attached to wrong turn: %v, want [u2:image:0]", imageParts)
	}
}

func itoa(v uint64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
