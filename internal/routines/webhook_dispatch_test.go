package routines

import (
	"context"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/share"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/webhook"
)

// A caller cancelled after the run was claimed (a redelivery request that
// disconnected during launch) must still settle both receipts, so the
// routine is not left with a running run that blocks the next one.
func TestWebhookDispatchCancelledDuringLaunchSettlesRun(t *testing.T) {
	h := newHarness(t)
	routine, err := h.svc.Create(t.Context(), validInput())
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := h.db.SaveWebhookInbox(ctx, state.WebhookInbox{ID: "inbox", RoutineID: "inbox", RelayURL: "https://relay", Identity: "id"}); err != nil {
		t.Fatal(err)
	}
	if err := h.db.SaveWebhookSubscription(ctx, state.WebhookSubscription{ID: "sub", InboxID: "inbox", RoutineID: routine.ID}); err != nil {
		t.Fatal(err)
	}
	dispatch := func(ctx context.Context, id string) {
		t.Helper()
		if _, err := h.db.AcceptWebhookDelivery(t.Context(), "inbox", id, "POST webhook", "{}", "{}", "", 1); err != nil {
			t.Fatal(err)
		}
		e := share.InboxEnvelope{InboxID: "inbox", DeliveryID: id, Body: []byte("{}")}
		if err := webhook.Dispatch(ctx, h.db, h.svc, "inbox", id, e, time.UnixMilli(h.now.Load())); err != nil {
			t.Fatal(err)
		}
	}

	cancelled, cancel := context.WithCancel(t.Context())
	h.host.onEnsure, h.host.err = cancel, context.Canceled
	dispatch(cancelled, "d1")
	runs, err := h.db.ListRoutineRuns(ctx, routine.ID)
	if err != nil || len(runs) != 1 || runs[0].State != RunFailure {
		t.Fatalf("cancelled launch left runs %+v, %v", runs, err)
	}

	h.host.onEnsure, h.host.err = nil, nil
	h.now.Add(1)
	dispatch(t.Context(), "d2")
	if runs, err := h.db.ListRoutineRuns(ctx, routine.ID); err != nil || len(runs) != 2 {
		t.Fatalf("next run did not start: %+v, %v", runs, err)
	}
}
