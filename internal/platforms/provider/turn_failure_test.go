package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionfailure"
)

func TestTurnFailureReplayDoesNotAdvancePastFailedCommit(t *testing.T) {
	f := newFake(t, allCapabilities())
	f.hello.Capabilities.Replay = true
	f.events = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if r.URL.Query().Get("after") == "3" {
			return
		}
		_, _ = fmt.Fprint(w, "id: 2\ndata: {\"type\":\"session.error\",\"properties\":{\"sessionID\":\"s\",\"eventID\":\"managed:stamped\",\"occurredAt\":20,\"error\":{\"name\":\"Error\",\"message\":\"failed\"}}}\n\n"+
			"id: 3\ndata: {\"type\":\"session.error\",\"properties\":{\"sessionID\":\"s\",\"eventID\":\"temporary\",\"occurredAt\":21,\"transient\":true,\"error\":{\"name\":\"Error\",\"message\":\"retrying\"}}}\n\n")
	}
	a := f.adapter(t)
	a.seq = 1
	badWrite := errors.New("commit unavailable")
	attempts, commits := 0, 0
	a.SetSessionEventSink(platforms.SessionEventSink{OnTurnFailure: func(_ context.Context, _ string, f sessionfailure.Failure) error {
		attempts++
		if f.EventID != "managed:stamped" || f.SessionID != "s" || f.OccurredAt != 20 || a.seq != 1 {
			t.Fatalf("unexpected callback before commit: %+v cursor=%d", f, a.seq)
		}
		if attempts == 1 {
			return badWrite
		}
		commits++
		return nil
	}})
	read := func() error {
		return a.streamURL(t.Context(), "", a.seq, io.Discard, nil, fmt.Sprintf("/events?consumer=headless&after=%d", a.seq), true)
	}
	if err := read(); !errors.Is(err, badWrite) || a.seq != 1 {
		t.Fatalf("failed commit advanced cursor to %d: %v", a.seq, err)
	}
	for range 2 {
		if err := read(); err != nil || a.seq != 3 {
			t.Fatalf("replay did not settle: cursor=%d err=%v", a.seq, err)
		}
	}
	if attempts != 2 || commits != 1 {
		t.Fatalf("attempts=%d commits=%d", attempts, commits)
	}
}
