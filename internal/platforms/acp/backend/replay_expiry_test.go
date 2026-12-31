package acpbackend

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// messageEvents lists which messages events update ("+") and remove ("-").
func messageEvents(t *testing.T, events []providerprotocol.Event) (out []string) {
	t.Helper()
	for _, e := range events {
		var props struct {
			MessageID string
			Info      struct{ ID string }
		}
		if err := json.Unmarshal(e.Properties, &props); err != nil {
			t.Fatal(err)
		}
		switch e.Type {
		case "message.updated":
			out = append(out, "+"+props.Info.ID)
		case "message.removed":
			out = append(out, "-"+props.MessageID)
		}
	}
	return out
}

// runningAfterUnreadTurn ends a turn that cannot be read back, starts another
// one and expires the first while the second runs. It returns the message
// events since the first turn ended, and those of the expiry alone.
func runningAfterUnreadTurn(t *testing.T, b *backend, opts Options, prepare func()) (since, expiry []string) {
	t.Helper()
	before := len(replayedEvents(t, b))
	prepare()
	if err := os.WriteFile(filepath.Join(opts.Dir, "wait"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"tools"}`, 204, nil)
	waitShown(t, b, "third")
	running := len(replayedEvents(t, b))
	expireRetained(b)
	b.sweepRetained(t.Context())
	events := replayedEvents(t, b)
	if !b.sup.Active(fakeID) || !b.canAck(b.get(fakeID)) {
		t.Fatal("the expired turn was not released during the running one")
	}
	return messageEvents(t, events[before:]), messageEvents(t, events[running:])
}

func waitShown(t *testing.T, b *backend, text string) {
	t.Helper()
	eventually(t, "the text "+text, func() bool {
		_, parts := shownParts(t, b)
		for _, p := range parts {
			if p["text"] == text {
				return true
			}
		}
		return false
	})
}

func TestExpiredReplayTurnKeepsMessagesTheAgentStored(t *testing.T) {
	b, opts, _ := replaySession(t)
	fails := filepath.Join(opts.Dir, "load-fails")
	if err := os.WriteFile(fails, nil, 0600); err != nil {
		t.Fatal(err)
	}
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
	since, _ := runningAfterUnreadTurn(t, b, opts, func() {
		if err := os.Remove(fails); err != nil {
			t.Fatal(err)
		}
	})
	id := fakeID + ":acp:"
	if want := []string{"+" + id + "2", "+" + id + "3"}; !slices.Equal(since, want) {
		t.Fatalf("message events = %q, want %q", since, want)
	}
}

func TestExpiredReplayTurnKeepsTheRunningTurnsMessages(t *testing.T) {
	b, opts, _ := replaySession(t)
	sendReplay(t, b, `{"Message":"crash forgotten"}`, db.StatusError)
	since, expiry := runningAfterUnreadTurn(t, b, opts, func() {
		if err := os.Remove(filepath.Join(opts.Dir, "lock")); err != nil {
			t.Fatal(err)
		}
	})
	if len(expiry) != 0 {
		t.Fatalf("expiry changed messages of the running turn: %q", expiry)
	}
	// The new turn has the same IDs, so the lost messages go before it starts.
	id := fakeID + ":acp:"
	if want := []string{"-" + id + "0", "-" + id + "1", "+" + id + "0", "+" + id + "1"}; !slices.Equal(since, want) {
		t.Fatalf("message events = %q, want %q", since, want)
	}
}

func TestExpiredReplayTurnRetractsOnlyWhatIngestionLacks(t *testing.T) {
	b, opts, s := replaySession(t)
	sendReplay(t, b, `{"Message":"crash unanswered"}`, db.StatusError)
	confirmReplay(t, b, storedReplay(t, opts)) // the prompt only
	before := len(replayedEvents(t, b))
	expireRetained(b)
	b.sweepRetained(t.Context())
	id := fakeID + ":acp:"
	if got, want := messageEvents(t, replayedEvents(t, b)[before:]), []string{"-" + id + "1"}; !slices.Equal(got, want) {
		t.Fatalf("message events = %q, want %q", got, want)
	}
	if last := b.lifecycle(s).LatestMessageID; !b.canAck(s) || last != id+"0" {
		t.Fatalf("latest message = %q", last)
	}
}
