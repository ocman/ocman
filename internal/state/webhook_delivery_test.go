package state_test

import (
	"testing"
	"time"

	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestAcceptWebhookDeliveryRecoversAfterStoredError(t *testing.T) {
	db := statetest.Open(t)
	ctx := t.Context()
	now := time.Now().UTC()

	if err := db.SaveWebhookInbox(ctx, state.WebhookInbox{
		ID:        "inbox-1",
		Name:      "CI",
		RoutineID: "inbox-1",
		RelayURL:  "https://relay.example.test",
		Identity:  "AGE-SECRET-KEY-TEST",
	}); err != nil {
		t.Fatalf("SaveWebhookInbox: %v", err)
	}
	if err := db.RecordWebhookDeliveryError(ctx, "inbox-1", "del-1", "transient failure", now); err != nil {
		t.Fatalf("RecordWebhookDeliveryError: %v", err)
	}

	accepted, err := db.AcceptWebhookDelivery(ctx, "inbox-1", "del-1", "Build ok", `{"ok":true}`, `{}`, `{}`, now.UnixMilli())
	if err != nil {
		t.Fatalf("AcceptWebhookDelivery after error: %v", err)
	}
	if !accepted {
		t.Fatal("expected previously failed delivery to be durably accepted on retry")
	}

	deliveries, err := db.ListWebhookDeliveries(ctx, "inbox-1", 10)
	if err != nil {
		t.Fatalf("ListWebhookDeliveries: %v", err)
	}
	if len(deliveries) != 1 {
		t.Fatalf("got %d deliveries, want 1", len(deliveries))
	}
	got := deliveries[0]
	if !got.Accepted || got.Attempts != 0 || got.LastError != "" || got.Body != `{"ok":true}` {
		t.Fatalf("unexpected delivery state after recovery: %+v", got)
	}

	// Duplicate acceptance of an already-accepted delivery must be idempotent.
	dup, err := db.AcceptWebhookDelivery(ctx, "inbox-1", "del-1", "Build ok", `{"ok":true}`, `{}`, `{}`, now.UnixMilli())
	if err != nil {
		t.Fatalf("duplicate AcceptWebhookDelivery: %v", err)
	}
	if dup {
		t.Fatal("expected duplicate delivery acceptance to return false")
	}
}
