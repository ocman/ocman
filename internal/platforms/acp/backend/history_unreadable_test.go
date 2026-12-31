package acpbackend

import (
	"errors"
	"testing"
	"time"
)

// Native history that stays unreadable must not pin an expired head forever:
// once a grace past expiry passed, its live messages are retracted.
func TestPersistentlyUnreadableHistoryReleasesExpiredTurns(t *testing.T) {
	b, history := lagSession(t)
	settleTurn(t, b, "one")
	s := b.get(fakeID)
	history.err = errors.New("native transcript unreadable")
	ageRetained(b, retainTimeout)
	b.sweepRetained(t.Context())
	if b.canAck(s) {
		t.Fatal("one unreadable read released a turn native history may hold")
	}
	ageRetained(b, retainTimeout)
	b.sweepRetained(t.Context())
	if !b.canAck(s) {
		t.Fatal("persistently unreadable native history pinned an expired turn")
	}
	assertNoLiveReplay(t, b)
	if got := b.lifecycle(s).LatestMessageID; got != "" {
		t.Fatalf("latest message still points at a retracted live message: %q", got)
	}
}

// ageRetained moves every retained turn's settlement d into the past.
func ageRetained(b *backend, d time.Duration) {
	s := b.get(fakeID)
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range s.retained {
		s.retained[i].settled = s.retained[i].settled.Add(-d)
	}
}
