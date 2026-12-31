package queuesvc

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// externalStatus is an idle session that only the user may continue.
type externalStatus struct {
	statusStub
	external *bool
}

func (s externalStatus) External(context.Context, string, string) bool { return *s.external }

func TestExternalSessionHoldsAgentMessagesOnEveryDrain(t *testing.T) {
	const platform, id = "grok", "cli"
	for _, path := range []string{"enqueue", "idle", "sweep", "setup-completion"} {
		t.Run(path, func(t *testing.T) {
			external := true
			store, sender := &memStore{}, &recSender{}
			svc := New(store, sender, externalStatus{statusStub{ok: true, completed: true}, &external}, nil)
			drain := func() {
				switch path {
				case "idle":
					svc.Flush(t.Context(), platform, id)
				case "sweep":
					svc.Sweep(t.Context())
				case "setup-completion":
					svc.TryFlush(t.Context(), platform, id)
				}
			}
			receipt, err := svc.EnqueueFrom(t.Context(), state.QueuedByAgentSession("caller"), platform, path != "enqueue", platforms.SendMessageRequest{SessionID: id, Message: "agent"})
			if err != nil || receipt.Sent {
				t.Fatalf("enqueue = %+v, %v", receipt, err)
			}
			for range state.QueuedMessageAttemptLimit + 1 {
				drain()
			}
			rows, err := svc.List(t.Context(), platform, id)
			if got := sender.messages(); err != nil || len(got) != 0 || len(rows) != 1 || rows[0].Attempts != 0 || rows[0].Blocked {
				t.Fatalf("sent %q, held %+v, %v", got, rows, err)
			}

			// The user's own message continues the session and is not kept waiting.
			sender.onSend = func() { external = false }
			if err := svc.Enqueue(t.Context(), platform, true, platforms.SendMessageRequest{SessionID: id, Message: "user"}); err != nil {
				t.Fatal(err)
			}
			svc.Flush(t.Context(), platform, id)
			if got := sender.messages(); !slices.Equal(got, []string{"user"}) {
				t.Fatalf("sent %q", got)
			}
			svc.Flush(t.Context(), platform, id)
			if got := sender.messages(); !slices.Equal(got, []string{"user", "agent"}) {
				t.Fatalf("sent %q", got)
			}
		})
	}
}

// refusingSender is a platform that found the session external itself.
type refusingSender struct{ got platforms.SendMessageRequest }

func (r *refusingSender) SendNow(_ context.Context, _ string, req platforms.SendMessageRequest) error {
	r.got = req
	return errors.Join(platforms.ErrUserMustContinue)
}

func TestRefusedExternalSendCountsNoFailure(t *testing.T) {
	sender := &refusingSender{}
	svc := New(&memStore{}, sender, statusStub{ok: true}, nil)
	if _, err := svc.EnqueueFrom(t.Context(), state.QueuedByAgent, "grok", false, platforms.SendMessageRequest{SessionID: "cli", Message: "agent"}); err != nil {
		t.Fatal(err)
	}
	rows, err := svc.List(t.Context(), "grok", "cli")
	if err != nil || len(rows) != 1 || rows[0].Attempts != 0 || !sender.got.Automatic {
		t.Fatalf("held %+v, %v, sent %+v", rows, err, sender.got)
	}
}
