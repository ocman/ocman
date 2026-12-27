package httpx

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func TestBusyErrorShowsRecoveryInstructions(t *testing.T) {
	const recovery = "Another Codex process owns this thread. Close the session in that process and retry."
	for _, tt := range []struct {
		err  error
		want string
	}{
		{&platforms.BusyError{Message: recovery, Cause: errors.New("internal RPC -32600")}, recovery},
		{&platforms.BusyError{}, "session is currently processing a prompt; try again in a moment"},
		{platforms.ErrBusy, "session is currently processing a prompt; try again in a moment"},
	} {
		w := httptest.NewRecorder()
		WritePlatformError(w, "sending message", fmt.Errorf("send: %w", tt.err))
		if w.Code != http.StatusConflict || strings.TrimSpace(w.Body.String()) != tt.want {
			t.Fatalf("response = %d %q, want 409 %q", w.Code, w.Body.String(), tt.want)
		}
	}
}

func TestSessionPlatformErrorLogsIdentifiers(t *testing.T) {
	logger := log.StandardLogger()
	oldHooks := logger.ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { logger.ReplaceHooks(oldHooks) })
	hook := logtest.NewGlobal()

	cause := errors.New("internal adapter failure")
	w := httptest.NewRecorder()
	WriteSessionPlatformError(w, "fetching session", cause, "cnx_work", "Claude Code", "test-session")

	if w.Code != http.StatusBadGateway || strings.TrimSpace(w.Body.String()) != "failed to reach platform instance" {
		t.Fatalf("unexpected response: %d %q", w.Code, w.Body.String())
	}
	entry := hook.LastEntry()
	if entry == nil {
		t.Fatal("expected a platform error log")
	}
	loggedErr, _ := entry.Data[log.ErrorKey].(error)
	if entry.Message != "fetching session" || !errors.Is(loggedErr, cause) ||
		entry.Data["platform"] != platforms.ID("cnx_work") || entry.Data["platform_name"] != "Claude Code" || entry.Data["session_id"] != "test-session" {
		t.Fatalf("unexpected log entry: %+v", entry)
	}
}
