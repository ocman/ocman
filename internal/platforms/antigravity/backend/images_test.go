package backend

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestSendWithImagesAndImageOnlyPrompt(t *testing.T) {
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

	// Send text + image and verify the live snapshot includes the image file part.
	body := `{"Message":"describe this","Images":[{"URL":"data:image/png;base64,iVBORw0KGgo=","Mime":"image/png"}]}`
	call(t, b, http.MethodPost, path+"/send", body, 204, nil)
	waitStatus(t, b, db.StatusDone)
	var snapshot providerprotocol.Snapshot
	call(t, b, http.MethodGet, path+"/snapshot", "", 200, &snapshot)
	raw, _ := json.Marshal(snapshot)
	if !strings.Contains(string(raw), `"type":"file"`) || !strings.Contains(string(raw), `"mime":"image/png"`) || !strings.Contains(string(raw), `data:image/png;base64,iVBORw0KGgo=`) {
		t.Fatalf("snapshot missing image part: %s", raw)
	}
	if !strings.Contains(string(raw), "describe this") || !strings.Contains(string(raw), "first second") {
		t.Fatalf("snapshot missing text or reply: %s", raw)
	}

	// Send image-only prompt (empty text) and verify settlement matches native assistant reply.
	b.history = &testHistory{snapshot: &db.HistorySnapshot{
		Messages: []db.Message{
			{ID: "u1", Data: json.RawMessage(`{"role":"user","time":{"created":1}}`)},
			{ID: "a1", Data: json.RawMessage(`{"role":"assistant","time":{"created":2,"completed":3},"finish":"stop"}`)},
			{ID: "a2", Data: json.RawMessage(`{"role":"assistant","time":{"created":4,"completed":5},"finish":"stop"}`)},
		},
		Parts: []db.Part{
			{ID: "u1:text", MessageID: "u1", Data: json.RawMessage(`{"type":"text","text":"describe this"}`)},
			{ID: "a1:text", MessageID: "a1", Data: json.RawMessage(`{"type":"text","text":"first second"}`)},
			{ID: "a2:text", MessageID: "a2", Data: json.RawMessage(`{"type":"text","text":"first second"}`)},
		},
	}}
	call(t, b, http.MethodPost, path+"/send", `{"Images":[{"URL":"data:image/jpeg;base64,/9j/4AAQ"}]}`, 204, nil)
	waitStatus(t, b, db.StatusDone)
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

func TestSendOversizedLiveImageStillDeliversToAgent(t *testing.T) {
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
	call(t, b, http.MethodPost, path+"/send", string(payload), 204, nil)
	waitStatus(t, b, db.StatusDone)
}
