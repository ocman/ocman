package acpbackend

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// However a turn ends, consumers get one idle edge with its outcome and the
// session takes the next send.
func TestTurnSettlesOnceWhateverItsOutcome(t *testing.T) {
	for prompt, want := range map[string]db.SessionStatus{
		"hello": db.StatusDone, "rpc-error": db.StatusError, "abort": db.StatusInterrupted,
	} {
		t.Run(prompt, func(t *testing.T) {
			b, _ := lagSession(t)
			path := "/sessions/" + fakeID
			call(t, b, http.MethodPost, path+"/send", `{"Message":"`+prompt+`"}`, 204, nil)
			if prompt == "abort" {
				waitChunks(t, b)
				call(t, b, http.MethodPost, path+"/abort", `{}`, 204, nil)
			}
			waitStatus(t, b, want)
			expectSettledOnce(t, b, want)
			call(t, b, http.MethodPost, path+"/send", `{"Message":"next"}`, 204, nil)
			waitStatus(t, b, db.StatusDone)
		})
	}
}

// A final event too large to publish cannot be sent again: its turn fails
// instead of staying busy.
func TestTurnWithOversizedFinalEventFails(t *testing.T) {
	b, _ := lagSession(t)
	s := b.get(fakeID)
	// Every event naming this turn's messages exceeds the event size limit.
	tr := beginTestTurn(t, b, s, "agy-live-"+strings.Repeat("x", providerprotocol.MaxEventBytes))
	select {
	case <-runUnsent(b, s, tr):
	case <-time.After(5 * time.Second):
		t.Fatal("the turn did not settle")
	}
	expectSettledOnce(t, b, db.StatusError)
	if err := b.send(t.Context(), s, platforms.SendMessageRequest{Message: "next"}); err != nil {
		t.Fatalf("send after a failed turn: %v", err)
	}
}

func expectSettledOnce(t *testing.T, b *backend, want db.SessionStatus) {
	t.Helper()
	if got := b.lifecycle(b.get(fakeID)).Status; got != want || b.sup.Active(fakeID) {
		t.Fatalf("status = %s, active = %v, want %s and released", got, b.sup.Active(fakeID), want)
	}
	idles, last := 0, ""
	for _, ev := range replay(t, b) {
		switch ev.Type {
		case "session.idle":
			idles++
		case "session.status":
			last = string(ev.Properties)
		}
	}
	if idles != 1 || !strings.Contains(last, `"`+string(want)+`"`) {
		t.Fatalf("published %d idle edges and final status %s, want 1 and %s", idles, last, want)
	}
}
