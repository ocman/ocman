package statev2

import "testing"

func TestSharingBaselineFreezesOwnerReplyOrderAtUpgrade(t *testing.T) {
	d := openTestDB(t)
	b := fixture("first")
	b.Parts = nil
	b.Messages = []Message{
		{ID: "previous", Position: 0, Role: "assistant", Finish: "stop", CreatedAt: 200, CompletedAt: 210, ConversationVisible: true},
		{ID: "latest", Position: 1, Role: "assistant", Finish: "stop", CreatedAt: 100, CompletedAt: 110, ConversationVisible: true},
		{ID: "tool", Position: 2, Role: "assistant", Finish: "tool-calls", CreatedAt: 300, CompletedAt: 310, ConversationVisible: true},
	}
	commit(t, d, b)
	if _, err := d.db.Exec(`DROP TABLE sharing_baseline;` + sharingBaselineSchema); err != nil {
		t.Fatal(err)
	}
	b.Messages = append(b.Messages, Message{ID: "after-upgrade", Position: 3, Role: "assistant", Finish: "stop", CreatedAt: 400, CompletedAt: 410, ConversationVisible: true})
	b.Checkpoint = nil
	b.ExpectedRevision = 1
	commit(t, d, b)
	if got, err := d.SharingBaseline(t.Context(), b.Session.Key); err != nil || got != "latest" {
		t.Fatalf("baseline = %q, err = %v", got, err)
	}
}
