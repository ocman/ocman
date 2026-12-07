package opencode

import (
	"testing"

	"github.com/ocman/ocman/internal/db"
	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
)

func TestSessionStatusOnPortDoesNotReadHistoricalMessages(t *testing.T) {
	// Invalid historical JSON makes any attempt to parse the transcript fail.
	// Only the newest message is relevant to the terminal status.
	messages := make([]string, 1000)
	for i := range messages {
		messages[i] = "not json"
	}
	messages = append(messages, `{"role":"assistant","finish":"stop"}`)
	database := newTestDBWithSessions(t, []testSession{{id: "s", directory: "/repo", messages: messages}})
	a := New(database, nil, nil, ocapi.Auth{})
	a.ObserveSessionStatus("7777", 0, "s", "idle")
	status, err := a.SessionStatusOnPort("s", "7777")
	if err != nil || status != db.StatusWaiting {
		t.Fatalf("status=%q err=%v, want waiting without reading history", status, err)
	}
}
