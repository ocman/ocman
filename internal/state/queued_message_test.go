package state

import (
	"strings"
	"testing"
)

// The delivery path must never wildcard on platform: an empty platform
// used to match every platform, so an idle edge from the local instance
// could pop a remote session's head just because the bare ids collided.
func TestDeliveryQueriesDoNotWildcardPlatform(t *testing.T) {
	db := openTestStateDB(t)
	if err := db.EnqueueMessage(t.Context(), QueuedMessage{
		ID: "id-1", Platform: "r-box:opencode", SessionID: "s1", Text: "hi", CreatedAt: 1,
	}); err != nil {
		t.Fatalf("EnqueueMessage: %v", err)
	}

	head, err := db.HeadQueuedMessage(t.Context(), "", "s1")
	if err != nil {
		t.Fatalf("HeadQueuedMessage: %v", err)
	}
	if head != nil {
		t.Fatalf("head = %+v, want nil: an empty platform is not an identity", head)
	}
	if n, err := db.CountQueuedMessages(t.Context(), "", "s1"); err != nil || n != 0 {
		t.Fatalf("count = %d (err %v), want 0 for an empty platform", n, err)
	}
	if msgs, err := db.ListQueuedMessages(t.Context(), "", "s1"); err != nil || len(msgs) != 0 {
		t.Fatalf("list = %+v (err %v), want none for an empty platform", msgs, err)
	}

	// Naming the owner resolves it.
	head, err = db.HeadQueuedMessage(t.Context(), "r-box:opencode", "s1")
	if err != nil || head == nil {
		t.Fatalf("HeadQueuedMessage(owner): %v head=%v", err, head)
	}
	if head.Platform != "r-box:opencode" {
		t.Fatalf("head platform = %q, want the stored compound id", head.Platform)
	}
}

// TestSessionsWithQueuedMessages_SkipsArchived pins that the drain
// sweep ignores archived sessions. Sending into one advances its
// time_updated past archived_at, which auto-unarchives it — the session
// resurrects itself and burns tokens on an abandoned turn.
func TestSessionsWithQueuedMessages_SkipsArchived(t *testing.T) {
	db := openTestStateDB(t)
	_ = db.EnqueueMessage(t.Context(), QueuedMessage{ID: "a", Platform: "opencode", SessionID: "live", Text: "a", CreatedAt: 1})
	_ = db.EnqueueMessage(t.Context(), QueuedMessage{ID: "b", Platform: "opencode", SessionID: "gone", Text: "b", CreatedAt: 1})
	if err := db.ArchiveSession(t.Context(), "opencode", "gone", 100); err != nil {
		t.Fatalf("ArchiveSession: %v", err)
	}

	got, err := db.SessionsWithQueuedMessages(t.Context())
	if err != nil {
		t.Fatalf("SessionsWithQueuedMessages: %v", err)
	}
	if len(got) != 1 || got[0].SessionID != "live" {
		t.Fatalf("got %+v, want only the unarchived session", got)
	}

	// Unarchiving makes it eligible again.
	if err := db.UnarchiveSession(t.Context(), "opencode", "gone"); err != nil {
		t.Fatalf("UnarchiveSession: %v", err)
	}
	if got, _ := db.SessionsWithQueuedMessages(t.Context()); len(got) != 2 {
		t.Fatalf("got %+v after unarchive, want both sessions", got)
	}
}

// TestQueuedMessageBlocking pins the dead-letter path: a message that
// keeps failing to send must stop blocking the rest of its session's
// queue. The drain is strictly head-first, so one permanently
// unsendable message silently stalled every later message forever.
func TestQueuedMessageBlocking(t *testing.T) {
	db := openTestStateDB(t)
	for _, id := range []string{"stuck", "next"} {
		if err := db.EnqueueMessage(t.Context(), QueuedMessage{ID: id, Platform: "opencode", SessionID: "s1", Text: id, CreatedAt: 1}); err != nil {
			t.Fatalf("EnqueueMessage %s: %v", id, err)
		}
	}

	// Failures below the limit keep the message at the head for retry.
	for i := 1; i < QueuedMessageAttemptLimit; i++ {
		blocked, err := db.RecordQueuedMessageFailure(t.Context(), "stuck", "boom")
		if err != nil {
			t.Fatalf("RecordQueuedMessageFailure: %v", err)
		}
		if blocked {
			t.Fatalf("message blocked after %d attempts, want %d", i, QueuedMessageAttemptLimit)
		}
		head, _ := db.HeadQueuedMessage(t.Context(), "opencode", "s1")
		if head == nil || head.ID != "stuck" {
			t.Fatalf("head = %v, want stuck while retrying", head)
		}
	}

	blocked, err := db.RecordQueuedMessageFailure(t.Context(), "stuck", "session deleted")
	if err != nil {
		t.Fatalf("RecordQueuedMessageFailure: %v", err)
	}
	if !blocked {
		t.Fatalf("message not blocked after %d attempts", QueuedMessageAttemptLimit)
	}

	// The rest of the queue drains past it.
	head, err := db.HeadQueuedMessage(t.Context(), "opencode", "s1")
	if err != nil {
		t.Fatalf("HeadQueuedMessage: %v", err)
	}
	if head == nil || head.ID != "next" {
		t.Fatalf("head = %v, want next once stuck is blocked", head)
	}

	// The blocked row stays visible to the user, with its reason.
	all, err := db.ListQueuedMessages(t.Context(), "opencode", "s1")
	if err != nil {
		t.Fatalf("ListQueuedMessages: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("listed %d messages, want both", len(all))
	}
	var stuck *QueuedMessage
	for i := range all {
		if all[i].ID == "stuck" {
			stuck = &all[i]
		}
	}
	if stuck == nil || !stuck.Blocked || stuck.LastError != "session deleted" {
		t.Fatalf("blocked row = %+v, want Blocked with its last error", stuck)
	}

	// A session whose whole queue is blocked is not swept.
	if _, err := db.RecordQueuedMessageFailure(t.Context(), "next", "boom"); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < QueuedMessageAttemptLimit; i++ {
		if _, err := db.RecordQueuedMessageFailure(t.Context(), "next", "boom"); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := db.SessionsWithQueuedMessages(t.Context()); len(got) != 0 {
		t.Fatalf("got %+v, want no sweepable sessions when all rows are blocked", got)
	}
}

func TestMoveQueuedMessage_SwapsAndRespectsBoundary(t *testing.T) {
	db := openTestStateDB(t)
	for _, id := range []string{"a", "b", "c"} {
		if err := db.EnqueueMessage(t.Context(), QueuedMessage{ID: id, Platform: "opencode", SessionID: "s1", Text: id, CreatedAt: 1}); err != nil {
			t.Fatalf("EnqueueMessage %s: %v", id, err)
		}
	}
	order := func() []string {
		msgs, _ := db.ListQueuedMessages(t.Context(), "opencode", "s1")
		ids := make([]string, len(msgs))
		for i, m := range msgs {
			ids[i] = m.ID
		}
		return ids
	}

	// Move 'b' up → [b a c].
	moved, err := db.MoveQueuedMessage(t.Context(), "b", -1)
	if err != nil || !moved {
		t.Fatalf("Move b up = (%v,%v)", moved, err)
	}
	if got := order(); got[0] != "b" || got[1] != "a" || got[2] != "c" {
		t.Fatalf("order = %v, want [b a c]", got)
	}

	// Move head 'b' up again → boundary no-op.
	moved, _ = db.MoveQueuedMessage(t.Context(), "b", -1)
	if moved {
		t.Fatal("moving head up should be a no-op")
	}

	// Invalid direction is rejected.
	if _, err := db.MoveQueuedMessage(t.Context(), "a", 0); err == nil {
		t.Fatal("direction 0 should error")
	}
}

// Moving a queue keeps its order, including a prepended row, behind the
// destination's existing rows, adapts selections and commits only with the
// caller's transaction.
func TestMoveQueuedMessagesTx(t *testing.T) {
	d := openTestStateDB(t)
	ctx := t.Context()
	for i, m := range []QueuedMessage{{ID: "a", Platform: "old", SessionID: "s1", Text: "one", Model: "old:m", Agent: "plan", Reasoning: "high"}, {ID: "b", Platform: "old", SessionID: "s1", Text: "two"}, {ID: "c", Platform: "new", SessionID: "s2", Text: "kept"}} {
		m.CreatedAt = int64(i)
		if err := d.EnqueueMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []struct{ id, text, after string }{{"n", "native", ""}, {"n2", "native2", "n"}} {
		if err := d.InsertQueuedMessageAfter(ctx, QueuedMessage{ID: m.id, Platform: "old", SessionID: "s1", Text: m.text}, m.after); err != nil {
			t.Fatal(err)
		}
	}
	move := func(commit bool) int {
		tx, err := d.SQL().BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := MoveQueuedMessagesTx(ctx, tx, Key{Platform: "old", SessionID: "s1"}, Key{Platform: "new", SessionID: "s2"}, func(m *QueuedMessage) {
			if m.Model == "old:m" {
				m.Model, m.Reasoning = "", ""
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		if commit {
			err = tx.Commit()
		} else {
			err = tx.Rollback()
		}
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	move(false)
	if n, _ := d.CountQueuedMessages(ctx, "old", "s1"); n != 4 {
		t.Fatalf("rolled back move changed the source: %d", n)
	}
	if n := move(true); n != 4 {
		t.Fatalf("moved %d", n)
	}
	rows, err := d.ListQueuedMessages(ctx, "new", "s2")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, row := range rows {
		got = append(got, row.Text)
	}
	if strings.Join(got, ",") != "kept,native,native2,one,two" {
		t.Fatalf("order = %v", got)
	}
	if rows[3].Model != "" || rows[3].Reasoning != "" || rows[3].Agent != "plan" {
		t.Fatalf("selections not adapted: %+v", rows[3])
	}
}

// A send that may have reached the agent is set aside at once, never retried.
func TestBlockQueuedMessage(t *testing.T) {
	db := openTestStateDB(t)
	for _, id := range []string{"maybe", "next"} {
		if err := db.EnqueueMessage(t.Context(), QueuedMessage{ID: id, Platform: "opencode", SessionID: "s1", Text: id, CreatedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.BlockQueuedMessage(t.Context(), "maybe", "unconfirmed"); err != nil {
		t.Fatal(err)
	}
	if head, err := db.HeadQueuedMessage(t.Context(), "opencode", "s1"); err != nil || head == nil || head.ID != "next" {
		t.Fatalf("head = %v %v, want next", head, err)
	}
	all, err := db.ListQueuedMessages(t.Context(), "opencode", "s1")
	if err != nil || len(all) != 2 || !all[0].Blocked || all[0].LastError != "unconfirmed" {
		t.Fatalf("listed %+v %v", all, err)
	}
}
