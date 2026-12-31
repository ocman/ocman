package acpbackend

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// A reaped child must have exited before a send may resume the same native
// conversation in a new one: two children would both write it.
func TestReapedChildExitsBeforeResume(t *testing.T) {
	b, _ := lagSession(t)
	s := b.get(fakeID)
	settleTurn(t, b, "one")
	old := residentClient(b, s)
	// The fake child lingers while this exists, and refuses to resume.
	if err := os.WriteFile(filepath.Join(s.dir, "exiting"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	reaped := make(chan struct{})
	go func() {
		defer close(reaped)
		b.reapClients(time.Now().Add(clientIdleTimeout + time.Second))
	}()
	deadline := time.Now().Add(5 * time.Second)
	for residentClient(b, s) == old {
		if time.Now().After(deadline) {
			t.Fatal("idle child was not reaped")
		}
		time.Sleep(time.Millisecond)
	}
	for {
		err := b.send(t.Context(), s, platforms.SendMessageRequest{Message: "two"})
		if err == nil {
			break
		}
		if !errors.Is(err, platforms.ErrBusy) || time.Now().After(deadline) {
			t.Fatalf("send while the reaped child exits: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitStatus(t, b, db.StatusDone)
	<-reaped
}
