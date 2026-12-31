package acpbackend

import (
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// A send that arrives once the idle reaper owns the session must wait for the
// child to exit and then succeed, not report a false busy result to a caller
// that would have to retry.
func TestSendWaitsForReaperOwnership(t *testing.T) {
	b, _ := lagSession(t)
	s := b.get(fakeID)
	settleTurn(t, b, "one")
	old := residentClient(b, s)

	owned, release := make(chan struct{}), make(chan struct{})
	b.reaperOwned = func(*session) {
		close(owned)
		<-release
	}
	stopped := make(chan bool, 1)
	go func() { stopped <- b.stopIdle(s) }()
	select {
	case <-owned:
	case <-time.After(5 * time.Second):
		t.Fatal("reaper did not take the session's operation lock")
	}

	sent := make(chan error, 1)
	go func() {
		sent <- b.send(t.Context(), s, platforms.SendMessageRequest{Message: "two"})
	}()
	select {
	case err := <-sent:
		close(release)
		t.Fatalf("send returned %v while the reaper owned the session; want it to wait", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)

	select {
	case err := <-sent:
		if err != nil {
			t.Fatalf("send after the reaper released the session: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("send did not resume after the reaper released the session")
	}
	if !<-stopped {
		t.Fatal("reaper did not stop the idle child")
	}
	if c := residentClient(b, s); c == nil || c == old {
		t.Fatalf("send resumed on client %p, want a new child replacing %p", c, old)
	}
	waitStatus(t, b, db.StatusDone)
}
