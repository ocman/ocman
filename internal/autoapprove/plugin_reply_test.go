package autoapprove

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

// The agent's event for a plugin's own reply must not start a user capture. The
// claim is taken before HandlePermissionReplied returns and released only after
// the row is written, so one of the two checks sees a wrong capture.
func TestObservedPluginReplyStartsNoUserCapture(t *testing.T) {
	store := statetest.Open(t)
	svc := NewService(Deps{Store: store, DefaultEnabled: true, SessionDir: func(string) (string, error) { return "/repo", nil }})
	finish := svc.BeginPluginReply(t.Context(), "fake", platforms.RespondPermissionRequest{
		SessionID: "ses", PermissionID: "per", Reply: "once", ByPlugin: true,
		Prompt: platforms.LivePrompt{"id": "per", "sessionID": "ses", "permission": "bash", "patterns": []any{"git push"}},
	})
	finish(t.Context(), nil)
	svc.HandlePermissionReplied(t.Context(), "ses", "per", "once")
	svc.autoApproveMu.Lock()
	status := svc.autoApprove[autoApproveKey("ses", "per")]
	claimed := status != nil && status.userCaptureStarted
	svc.autoApproveMu.Unlock()
	if claimed {
		t.Error("the plugin's own reply started a user capture")
	}
	row, ok, err := store.ApprovedPermission(t.Context(), "fake", "ses", "per")
	if err != nil || !ok || row.ApprovedBy != state.ApprovalActorPlugin {
		t.Fatalf("recorded %+v (%v), %v", row, ok, err)
	}
}

type stalledWriter struct {
	blocked, resume chan struct{}
	out             strings.Builder
}

func (w *stalledWriter) Write(p []byte) (int, error) {
	select {
	case w.blocked <- struct{}{}:
	default:
	}
	<-w.resume
	return w.out.Write(p)
}

// A viewer that stopped reading gets a bounded backlog, in order, and never
// holds up the sender.
func TestSinkQueueIsBoundedAndOrdered(t *testing.T) {
	w := &stalledWriter{blocked: make(chan struct{}, 1), resume: make(chan struct{})}
	resume := sync.OnceFunc(func() { close(w.resume) })
	t.Cleanup(resume)
	sink := &Sink{w: w}
	if !sink.enqueue("n", []byte("first"), nil) {
		t.Fatal("empty queue refused an event")
	}
	select {
	case <-w.blocked: // the first event is being written, the queue is empty
	case <-time.After(5 * time.Second):
		t.Fatal("the queue never started")
	}
	settled := make(chan struct{})
	for i := range maxQueuedEvents {
		var done func()
		if i == maxQueuedEvents-1 {
			done = func() { close(settled) }
		}
		if !sink.enqueue("n", fmt.Appendf(nil, "%d", i), done) {
			t.Fatalf("event %d refused", i)
		}
	}
	if sink.enqueue("n", []byte("overflow"), nil) {
		t.Error("the backlog of a stalled viewer is unbounded")
	}
	resume()
	select {
	case <-settled:
	case <-time.After(5 * time.Second):
		t.Fatal("queue did not drain")
	}
	want := "event: n\ndata: first\n\n"
	for i := range maxQueuedEvents {
		want += fmt.Sprintf("event: n\ndata: %d\n\n", i)
	}
	if got := w.out.String(); got != want {
		t.Errorf("delivered %q", got)
	}
}
