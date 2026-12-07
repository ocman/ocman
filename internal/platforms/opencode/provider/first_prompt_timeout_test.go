package opencode

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
)

func TestFirstPromptOutlivesReadTimeout(t *testing.T) {
	for _, named := range []bool{false, true} {
		t.Run(map[bool]string{false: "default", true: "named"}[named], func(t *testing.T) {
			shortenReadTimeout(t)
			var prompts atomic.Int32
			f := newV2Fake(t, true, func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodPost || r.URL.Path != "/api/session/cold/prompt" {
					return false
				}
				prompts.Add(1)
				select {
				case <-time.After(600 * time.Millisecond):
					writeJSONBody(w, `{"data":{"id":"msg_first"}}`)
				case <-r.Context().Done():
				}
				return true
			})
			h := legacyHTTP()
			if named {
				h = newHTTPState(ocapi.Auth{})
				h.api.Timeout = openCodeClient.Timeout
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if err := h.sendMessageOnPort(ctx, f.Port(), platforms.SendMessageRequest{SessionID: "cold", Message: "first", FirstPrompt: true}); err != nil {
				t.Fatalf("cold first prompt: %v", err)
			}
			if prompts.Load() != 1 {
				t.Fatalf("prompt submitted %d times", prompts.Load())
			}
			if err := h.sendMessageOnPort(ctx, f.Port(), platforms.SendMessageRequest{SessionID: "cold", Message: "follow-up"}); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("follow-up lost ordinary timeout: %v", err)
			}
		})
	}
}

func TestFirstPromptHonorsCallerCancellation(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancel", true: "deadline"}[deadline], func(t *testing.T) {
			started := make(chan struct{})
			a, _ := newOpsFixture(t, nil, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/prompt_async") {
					close(started)
					<-r.Context().Done()
					return
				}
				_, _ = w.Write([]byte(`{}`))
			})
			ctx, cancel := context.WithCancel(t.Context())
			want := context.Canceled
			if deadline {
				cancel()
				ctx, cancel = context.WithTimeout(t.Context(), 300*time.Millisecond)
				want = context.DeadlineExceeded
			}
			defer cancel()
			result := make(chan error, 1)
			go func() {
				result <- a.SendMessage(ctx, platforms.SendMessageRequest{SessionID: opsSID, Message: "first", FirstPrompt: true})
			}()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("first prompt never reached upstream")
			}
			if !deadline {
				cancel()
			}
			select {
			case err := <-result:
				if !errors.Is(err, want) {
					t.Fatalf("first prompt returned %v, want %v", err, want)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("first prompt ignored caller cancellation")
			}
		})
	}
}
