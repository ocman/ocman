package state

import (
	"encoding/json"
	"strings"
	"testing"
)

// A staged rotation key persists until a confirmed key replaces it, and it
// never appears in the inbox's JSON.
func TestWebhookPendingKeyStagesAndClears(t *testing.T) {
	d := openTestStateDB(t)
	ctx := t.Context()
	if err := d.SaveWebhookInbox(ctx, WebhookInbox{ID: "in", RoutineID: "in", RelayURL: "https://relay", Identity: "old"}); err != nil {
		t.Fatal(err)
	}
	if err := d.SetWebhookInboxPendingKey(ctx, "in", "staged"); err != nil {
		t.Fatal(err)
	}
	got, err := d.GetWebhookInboxByID(ctx, "in")
	if err != nil || got.PendingIdentity != "staged" || got.Identity != "old" {
		t.Fatalf("staged = %+v, %v", got, err)
	}
	listed, err := d.ListWebhookInboxes(ctx)
	if err != nil || len(listed) != 1 || listed[0].PendingIdentity != "staged" {
		t.Fatalf("listed = %+v, %v", listed, err)
	}
	if data, _ := json.Marshal(got); strings.Contains(string(data), "staged") {
		t.Fatalf("pending key leaked into JSON: %s", data)
	}
	if err := d.UpdateWebhookInboxKey(ctx, "in", "staged", 2); err != nil {
		t.Fatal(err)
	}
	got, err = d.GetWebhookInboxByID(ctx, "in")
	if err != nil || got.PendingIdentity != "" || got.Identity != "staged" || got.KeyVersion != 2 {
		t.Fatalf("confirmed = %+v, %v", got, err)
	}
}
