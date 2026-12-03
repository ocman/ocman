package state

import (
	"encoding/json"
	"strings"
	"testing"
)

// A staged rotation key persists until it is promoted, never appears in
// the inbox's JSON, and is promoted only while it is still the staged key
// and the stored version is older.
func TestWebhookPendingKeyStagesAndPromotesConditionally(t *testing.T) {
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
	// A plain key update leaves the stage alone.
	if err := d.UpdateWebhookInboxKey(ctx, "in", "explicit", 2); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.GetWebhookInboxByID(ctx, "in"); got.PendingIdentity != "staged" {
		t.Fatalf("plain update consumed the stage: %+v", got)
	}
	for _, miss := range []struct {
		pending string
		version int
	}{{"other", 3}, {"staged", 2}, {"staged", 1}, {"", 3}} {
		if ok, err := d.PromoteWebhookInboxPendingKey(ctx, "in", miss.pending, miss.version); err != nil || ok {
			t.Fatalf("promote %q v%d = %v, %v; want a miss", miss.pending, miss.version, ok, err)
		}
	}
	if ok, err := d.PromoteWebhookInboxPendingKey(ctx, "in", "staged", 3); err != nil || !ok {
		t.Fatalf("promote = %v, %v", ok, err)
	}
	got, err = d.GetWebhookInboxByID(ctx, "in")
	if err != nil || got.PendingIdentity != "" || got.Identity != "staged" || got.KeyVersion != 3 {
		t.Fatalf("promoted = %+v, %v", got, err)
	}
	if ok, _ := d.PromoteWebhookInboxPendingKey(ctx, "in", "staged", 4); ok {
		t.Fatal("a consumed stage was promoted twice")
	}
}
