package state

import (
	"strings"
	"testing"
)

func TestQueuedMessageCountsEmptyInput(t *testing.T) {
	d := openTestStateDB(t)
	counts, err := d.QueuedMessageCounts(t.Context(), nil)
	if err != nil || len(counts) != 0 {
		t.Fatalf("counts=%v err=%v", counts, err)
	}
}

func TestQueuedMessageCountsMatchesPerSessionTruth(t *testing.T) {
	d := openTestStateDB(t)
	ctx := t.Context()
	fixture := []QueuedMessage{
		{ID: "a1", Platform: "p", SessionID: "s1", Text: "one"},
		{ID: "a2", Platform: "p", SessionID: "s1", Text: "two"},
		{ID: "b1", Platform: "p", SessionID: "s2", Text: "three"},
		{ID: "c1", Platform: "q", SessionID: "s1", Text: "other platform"},
		{ID: "d1", Platform: "p", SessionID: "s3", Text: "blocked"},
	}
	for _, m := range fixture {
		if err := d.EnqueueMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	for range QueuedMessageAttemptLimit { // Dead-letter s3's only message.
		if _, err := d.RecordQueuedMessageFailure(ctx, "d1", "exhausted"); err != nil {
			t.Fatal(err)
		}
	}
	keys := []Key{
		{Platform: "p", SessionID: "s1"},
		{Platform: "p", SessionID: "s2"},
		{Platform: "q", SessionID: "s1"},
		{Platform: "p", SessionID: "s3"}, // blocked rows still count, as per-session listing reports them
		{Platform: "p", SessionID: "gone"},
		{Platform: "p", SessionID: "s1"}, // duplicate collapses
	}
	counts, err := d.QueuedMessageCounts(ctx, keys)
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 5 {
		t.Fatalf("counts = %v, want one entry per unique key", counts)
	}
	for _, key := range keys {
		listed, err := d.ListQueuedMessages(ctx, key.Platform, key.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		if counts[key] != len(listed) {
			t.Fatalf("%v: batch=%d per-session=%d", key, counts[key], len(listed))
		}
	}
}

func TestQueuedMessageCountsUsesSessionIndex(t *testing.T) {
	d := openTestStateDB(t)
	keys := `[{"Platform":"p","SessionID":"s"},{"Platform":"q","SessionID":"t"}]`
	plan := stateQueryPlan(t, d.db, queuedMessageCountsQuery, keys)
	if !strings.Contains(plan, "SEARCH q USING COVERING INDEX idx_queued_message_session (platform=? AND session_id=?)") {
		t.Fatalf("batched counts do not seek the session index:\n%s", plan)
	}
	if strings.Contains(plan, "SCAN queued_message") || strings.Contains(plan, "SCAN q") {
		t.Fatalf("batched counts scan the queue table:\n%s", plan)
	}
}
