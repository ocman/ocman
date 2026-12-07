package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
)

func TestReconciliationDoesNotResurrectConcurrentReplies(t *testing.T) {
	for _, kind := range []string{"permission", "question", "reject"} {
		t.Run(kind, func(t *testing.T) {
			f := newFake(t, allCapabilities())
			a := f.adapter(t)
			started, release := make(chan struct{}), make(chan struct{})
			path := "/permissions"
			if kind != "permission" {
				path = "/questions"
			}
			f.hook = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != path || r.Method != http.MethodGet {
					return false
				}
				close(started)
				<-release
				_ = json.NewEncoder(w).Encode([]platforms.LivePrompt{{"id": "p", "sessionID": "s"}})
				return true
			}
			done := make(chan error, 1)
			go func() {
				var err error
				if kind == "permission" {
					_, err = a.RefreshPermissions(t.Context(), "s")
				} else {
					_, err = a.RefreshQuestions(t.Context(), "s")
				}
				done <- err
			}()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("no refresh")
			}
			var err error
			switch kind {
			case "permission":
				err = a.RespondPermission(t.Context(), platforms.RespondPermissionRequest{SessionID: "s", PermissionID: "p"})
			case "question":
				err = a.RespondQuestion(t.Context(), platforms.RespondQuestionRequest{SessionID: "s", RequestID: "p"})
			case "reject":
				err = a.RejectQuestion(t.Context(), platforms.RejectQuestionRequest{SessionID: "s", RequestID: "p"})
			}
			close(release)
			requireNoError(t, err)
			if err := <-done; !errors.Is(err, ErrReconciliationConflict) {
				t.Fatal("conflicted refresh claimed authority", err)
			}
			var pending []platforms.LivePrompt
			if kind == "permission" {
				pending, _ = a.ListPermissions(t.Context(), "s")
			} else {
				pending, _ = a.ListQuestions(t.Context(), "s")
			}
			if len(pending) != 0 {
				t.Fatal("stale snapshot resurrected resolved prompt", pending)
			}
		})
	}
}

func TestTerminalStatusesAndBoundedFrames(t *testing.T) {
	for _, status := range []string{"waiting", "error", "interrupted", "idle"} {
		t.Run(status, func(t *testing.T) {
			f := newFake(t, allCapabilities())
			f.frames(fmt.Sprintf(`{"type":"session.status","properties":{"sessionID":"s","status":{"type":%q}}}`, status))
			a := f.adapter(t)
			requireNoError(t, a.ProxyEvents(t.Context(), "s", io.Discard, nil))
			expected := status
			if status == "idle" {
				expected = "done"
			}
			if a.LiveStatus("s").Status != expected {
				t.Fatal(a.LiveStatus("s"))
			}
		})
	}
	f := newFake(t, allCapabilities())
	f.events = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "id: 1\n")
		line := "data: " + strings.Repeat("x", 1<<20) + "\n"
		for i := 0; i < 9; i++ {
			if _, err := io.WriteString(w, line); err != nil {
				return
			}
		}
		_, _ = io.WriteString(w, "\n")
	}
	a := f.adapter(t)
	if err := a.ProxyEvents(t.Context(), "", io.Discard, nil); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatal(err)
	}
}

func TestHandshakeRequiresExplicitVersionAndCLI(t *testing.T) {
	for _, body := range []string{`{"providerId":"fake","cliVersion":"test-only"}`, `{"protocolVersion":1,"providerId":"fake"}`} {
		f := newFake(t, allCapabilities())
		f.hook = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/hello" {
				return false
			}
			_, _ = io.WriteString(w, body)
			return true
		}
		if _, err := New(t.Context(), f.socket); err == nil {
			t.Fatal("accepted incomplete handshake", body)
		}
	}
}
