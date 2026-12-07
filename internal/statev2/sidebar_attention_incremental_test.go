package statev2

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

// Contributions that shrink - hidden, deleted or corrected messages - can
// remove the stored maximum. Those cases must route to the full rebuild, and
// a fold must never inflate attention after them.
func TestStreamAttentionShrinkRebuildsAndMatchesParity(t *testing.T) {
	hide := func(m Message) Message { m.ConversationVisible = false; return m }
	flagged := func(m Message) Message { m.Extensions = json.RawMessage(`{"metadata":{"summary":true}}`); return m }
	for _, tc := range []struct {
		name           string
		messages       []Message
		removed        []string
		wantTurn, want int64
	}{
		{"remove max user prompt", nil, []string{"u1"}, 120, 100},
		{"remove max assistant turn", nil, []string{"a1"}, 0, 200},
		{"hide max user prompt", []Message{hide(attentionUser("u1", 200))}, nil, 120, 100},
		{"summary-flag max turn", []Message{flagged(attentionSeed("a1", 120))}, nil, 0, 200},
		{"correct completion backwards", []Message{{ID: "a1", Role: "assistant", CreatedAt: 40, ConversationVisible: true}}, nil, 0, 200},
		{"role switch to user", []Message{attentionUser("a1", 300)}, nil, 0, 300},
		{"hide with higher survivor", []Message{hide(attentionUser("u1", 200)), {ID: "u2", Role: "user", CreatedAt: 150, ConversationVisible: true}}, nil, 120, 150},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := openTestDB(t)
			b := attentionFixture()
			b.Messages = append(b.Messages, attentionUser("u1", 200))
			commit(t, d, b)
			assertAttention(t, d, 120, 200)
			key := b.Session.Key
			_, err := d.ApplyStream(t.Context(), StreamUpdate{InstanceID: "first", Checkpoint: CheckpointUpdate{Stream: "events", Cursor: "1"}, Batches: []StreamBatch{
				{Key: key, Messages: tc.messages, RemovedMessages: tc.removed},
			}})
			if err != nil {
				t.Fatal(err)
			}
			assertAttention(t, d, tc.wantTurn, tc.want)
			assertAttentionParity(t, d, key)
		})
	}
}

// attentionFixture seeds one session with a prompt, a terminal turn and a
// summary-flagged later row that must never count as attention.
func attentionFixture() Batch {
	return Batch{
		Session: Session{Key: Key{InstanceID: "first", SessionID: "session"}, Title: "t", Directory: "/project",
			CreatedAt: 10, UpdatedAt: 20, Extensions: json.RawMessage(`{}`), ReadFormat: ConversationReadFormat},
		Messages:   []Message{attentionUser("u0", 100), attentionSeed("a1", 120), attentionSummary("a0", 300)},
		Checkpoint: &CheckpointUpdate{Stream: "runtime/generation", Cursor: "1"},
	}
}

func attentionUser(id string, created int64) Message {
	return Message{ID: id, Role: "user", CreatedAt: created, ConversationVisible: true}
}

func attentionSeed(id string, completed int64) Message {
	return Message{ID: id, Role: "assistant", CreatedAt: completed - 10, CompletedAt: completed, Finish: "stop", ConversationVisible: true}
}

func attentionSummary(id string, created int64) Message {
	m := Message{ID: id, Role: "assistant", CreatedAt: created, CompletedAt: created + 10, Finish: "stop", ConversationVisible: true}
	m.Extensions = json.RawMessage(`{"metadata":{"summary":true}}`)
	return m
}

func assertAttentionParity(t *testing.T, d *DB, key Key) {
	t.Helper()
	before := attentionTable(t, d)
	tx, err := d.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := refreshSidebarAttention(t.Context(), tx, key); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if after := attentionTable(t, d); !reflect.DeepEqual(before, after) {
		t.Fatalf("incremental attention differs from full rebuild:\nbefore=%v\nafter=%v", before, after)
	}
}

func attentionTable(t *testing.T, d *DB) []string {
	t.Helper()
	rows, err := d.db.Query(`SELECT instance_id,session_id,last_turn_completed_at,last_user_prompt_at FROM sidebar_attention ORDER BY instance_id,session_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var instance, session string
		var turn, prompt int64
		if err := rows.Scan(&instance, &session, &turn, &prompt); err != nil {
			t.Fatal(err)
		}
		result = append(result, fmt.Sprintf("%s|%s|%d|%d", instance, session, turn, prompt))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}
