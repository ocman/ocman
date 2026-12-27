package statev2

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const rejectAttentionRebuild = `CREATE TRIGGER reject_rebuild BEFORE INSERT ON sidebar_attention BEGIN SELECT RAISE(ABORT,'attention rebuilt'); END`

// partialCommit applies a partial batch on top of attentionFixture's commit.
func partialCommit(t *testing.T, d *DB, session Session, messages []Message, parts []Part) {
	t.Helper()
	if _, err := d.Commit(t.Context(), Batch{Session: session, ExpectedRevision: 1, Messages: messages, Parts: parts}); err != nil {
		t.Fatalf("partial commit: %v", err)
	}
}

// A partial commit whose messages contribute at least as much as before must
// fold them into the stored row. A full rebuild inserts, so a BEFORE INSERT
// trigger makes one fail.
func TestCommitPartialAttentionFoldsWithoutFullRebuild(t *testing.T) {
	summary := attentionSummary("a2", 400)
	for _, tc := range []struct {
		name             string
		messages         []Message
		parts            []Part
		wantTurn, wantUp int64
	}{
		{"session metadata only", nil, nil, 120, 100},
		{"part of a message outside the batch", nil, []Part{{ID: "p", MessageID: "a1", Kind: "text", Text: "delta", TextPresent: true}}, 120, 100},
		{"unchanged message", []Message{attentionSeed("a1", 120)}, nil, 120, 100},
		{"append user prompt", []Message{attentionUser("u2", 200)}, nil, 120, 200},
		{"append terminal turn", []Message{attentionSeed("a2", 250)}, nil, 250, 100},
		{"append tool step", []Message{{ID: "a2", Role: "assistant", CreatedAt: 240, CompletedAt: 250, Finish: "tool-calls", ConversationVisible: true}}, nil, 120, 100},
		{"append error", []Message{{ID: "a2", Role: "assistant", CreatedAt: 300, HasError: true, ConversationVisible: true}}, nil, 300, 100},
		{"append summary", []Message{summary}, nil, 120, 100},
		{"append hidden prompt", []Message{{ID: "h", Role: "user", CreatedAt: 900}}, nil, 120, 100},
		{"advance completion", []Message{attentionSeed("a1", 130)}, nil, 130, 100},
		{"hide one prompt and add a later one", []Message{{ID: "u0", Role: "user", CreatedAt: 100}, attentionUser("u2", 200)}, nil, 120, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := openTestDB(t)
			b := attentionFixture()
			commit(t, d, b)
			if _, err := d.db.Exec(rejectAttentionRebuild); err != nil {
				t.Fatal(err)
			}
			partialCommit(t, d, b.Session, tc.messages, tc.parts)
			assertAttention(t, d, tc.wantTurn, tc.wantUp)
			dropAttentionTrigger(t, d)
			assertAttentionParity(t, d, b.Session.Key)
		})
	}
}

// A partial commit that lowers a contribution, or finds the stored row missing
// or stale, must still end equal to a full rebuild.
func TestCommitPartialAttentionRebuildsWhenFoldIsUnsafe(t *testing.T) {
	hidden := attentionUser("u1", 200)
	hidden.ConversationVisible = false
	removed := attentionUser("u1", 200)
	removed.SourceDeleted = true
	flagged := attentionSeed("a1", 120)
	flagged.Extensions = json.RawMessage(`{"metadata":{"summary":true}}`)
	for _, tc := range []struct {
		name, corrupt    string
		messages         []Message
		wantTurn, wantUp int64
	}{
		{"hide latest prompt", "", []Message{hidden}, 120, 100},
		{"remove latest prompt", "", []Message{removed}, 120, 100},
		{"flag latest turn as summary", "", []Message{flagged}, 0, 200},
		{"clear completion", "", []Message{{ID: "a1", Role: "assistant", CreatedAt: 110, ConversationVisible: true}}, 0, 200},
		{"switch role", "", []Message{attentionUser("a1", 300)}, 0, 300},
		{"missing row", `DELETE FROM sidebar_attention`, []Message{attentionUser("u2", 150)}, 120, 200},
		{"missing row without messages", `DELETE FROM sidebar_attention`, nil, 120, 200},
		{"stale row", `UPDATE sidebar_attention SET last_turn_completed_at=0,last_user_prompt_at=0`, []Message{attentionSeed("a1", 120)}, 120, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := openTestDB(t)
			b := attentionFixture()
			b.Messages = append(b.Messages, attentionUser("u1", 200))
			commit(t, d, b)
			if tc.corrupt != "" {
				if _, err := d.db.Exec(tc.corrupt); err != nil {
					t.Fatal(err)
				}
			}
			partialCommit(t, d, b.Session, tc.messages, nil)
			assertAttention(t, d, tc.wantTurn, tc.wantUp)
			assertAttentionParity(t, d, b.Session.Key)
		})
	}
}

// A failed attention write must roll back the whole commit on both paths.
func TestCommitAttentionFailureRollsBack(t *testing.T) {
	for _, complete := range []bool{false, true} {
		t.Run(fmt.Sprintf("complete=%t", complete), func(t *testing.T) {
			d := openTestDB(t)
			b := attentionFixture()
			commit(t, d, b)
			if _, err := d.db.Exec(`CREATE TRIGGER reject_write BEFORE UPDATE ON sidebar_attention BEGIN SELECT RAISE(ABORT,'injected attention write'); END`); err != nil {
				t.Fatal(err)
			}
			next := Batch{Session: b.Session, ExpectedRevision: 1, Messages: []Message{attentionUser("u2", 200)}, Complete: complete}
			if _, err := d.Commit(t.Context(), next); err == nil || !strings.Contains(err.Error(), "injected attention write") {
				t.Fatalf("attention failure did not abort the commit: %v", err)
			}
			if got := read(t, d, b.Session.Key); len(got.Messages) != len(b.Messages) {
				t.Fatalf("failed commit kept %d messages, want %d", len(got.Messages), len(b.Messages))
			}
		})
	}
}

// A complete snapshot removes messages it no longer lists, which the batch's
// own identities cannot reveal, so it always rebuilds.
func TestCommitCompleteAttentionRebuildsForOmittedMessages(t *testing.T) {
	d := openTestDB(t)
	b := attentionFixture()
	b.Messages = append(b.Messages, attentionUser("u1", 200))
	commit(t, d, b)
	b = attentionFixture()
	b.Complete, b.ExpectedRevision, b.Checkpoint = true, 1, nil
	if _, err := d.Commit(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	assertAttention(t, d, 120, 100)
	assertAttentionParity(t, d, b.Session.Key)
}

// attentionBenchmark opens a store holding one session of count finished turns.
func attentionBenchmark(b *testing.B, count int) (*DB, Batch, int64) {
	b.Helper()
	d, err := Open(b.TempDir() + "/conversation.db")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { d.Close() })
	if err := d.RegisterInstance(b.Context(), Instance{ID: "first", OwnerID: "owner", Platform: "claudecode", SourceKey: "fixture"}); err != nil {
		b.Fatal(err)
	}
	fixture := Batch{Session: *streamSession("history"), Complete: true}
	for i := range count {
		// One message a minute: packing a session into one hour would let the
		// hourly analytics refresh dominate the commit.
		m := attentionSeed(fmt.Sprintf("m%d", i), int64(i+1)*60_000)
		m.Position, m.Model = int64(i), "anthropic/model"
		fixture.Messages = append(fixture.Messages, m)
	}
	result, err := d.Commit(b.Context(), fixture)
	if err != nil {
		b.Fatal(err)
	}
	return d, fixture, result.Revision
}

// Measures a whole import that changes one message of a long session.
func BenchmarkCommitPartialAttention(b *testing.B) {
	for _, count := range []int{1000, 4000, 16000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			d, fixture, revision := attentionBenchmark(b, count)
			last := fixture.Messages[count-1]
			b.ResetTimer()
			for range b.N {
				last.CompletedAt++
				result, err := d.Commit(b.Context(), Batch{Session: fixture.Session, ExpectedRevision: revision, Messages: []Message{last}})
				if err != nil {
					b.Fatal(err)
				}
				revision = result.Revision
			}
		})
	}
}

// Compares only the attention step: the full rebuild every commit used to run
// against the capture and fold a partial commit runs now.
func BenchmarkAttentionRebuildVersusFold(b *testing.B) {
	for _, count := range []int{1000, 4000, 16000} {
		for _, mode := range []string{"rebuild", "fold"} {
			b.Run(fmt.Sprintf("%d/%s", count, mode), func(b *testing.B) {
				d, fixture, _ := attentionBenchmark(b, count)
				tx, err := d.db.BeginTx(b.Context(), nil)
				if err != nil {
					b.Fatal(err)
				}
				defer func() { _ = tx.Rollback() }()
				key, last := fixture.Session.Key, fixture.Messages[count-1:]
				b.ResetTimer()
				for range b.N {
					if mode == "rebuild" {
						err = refreshSidebarAttention(b.Context(), tx, key)
					} else {
						var ids string
						var before attentionFold
						if ids, before, err = captureAttention(b.Context(), tx, key, last); err == nil {
							err = foldSidebarAttention(b.Context(), tx, key, ids, before)
						}
					}
					if err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
