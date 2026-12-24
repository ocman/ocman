package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

func TestTooLargeMessageIsRefused(t *testing.T) {
	err := fmt.Errorf("remote: %w", platforms.ErrMessageTooLarge)
	rec := httptest.NewRecorder()
	writeSessionSvcError(rec, "sending message", err)
	if rec.Code != http.StatusRequestEntityTooLarge || rec.Header().Get(RefusedHeader) == "" {
		t.Fatalf("got %d, headers %v; want a refused 413", rec.Code, rec.Header())
	}
	if queuedSendReason(err) == "" {
		t.Fatal("the queue does not say why the message failed")
	}
}
