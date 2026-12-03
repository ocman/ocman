package statev2

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// The stream commit must fold the batch's contribution into the stored
// attention row instead of rescanning every retained message. A full rebuild
// writes through INSERT ... ON CONFLICT, so a BEFORE INSERT trigger makes the
// difference between a fold (UPDATE only) and a rebuild observable.
func TestStreamAttentionFoldsWithoutFullRebuild(t *testing.T) {
	for _, tc := range []struct {
		name           string
		messages       func() []Message
		wantTurn, want int64
		noWrite        bool
	}{
		{"append visible user prompt", func() []Message {
			return []Message{{ID: "u2", Role: "user", CreatedAt: 200, ConversationVisible: true}}
		}, 120, 200, false},
		{"append terminal assistant turn", func() []Message {
			return []Message{{ID: "a2", Role: "assistant", CreatedAt: 200, CompletedAt: 250, Finish: "stop", ConversationVisible: true}}
		}, 250, 100, false},
		{"append assistant error", func() []Message {
			return []Message{{ID: "a2", Role: "assistant", CreatedAt: 300, HasError: true, ErrorName: "x", ConversationVisible: true}}
		}, 300, 100, false},
		{"append summary-flagged turn", func() []Message {
			return []Message{{ID: "a2", Role: "assistant", CreatedAt: 300, CompletedAt: 350, Finish: "stop",
				ConversationVisible: true, Extensions: json.RawMessage(`{"metadata":{"summary":true}}`)}}
		}, 120, 100, false},
		{"unchanged envelope with part delta", nil, 120, 100, true},
		{"advanced completion", func() []Message {
			return []Message{attentionSeed("a1", 130)}
		}, 130, 100, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := openTestDB(t)
			commit(t, d, attentionFixture())
			triggers := `CREATE TRIGGER reject_rebuild BEFORE INSERT ON sidebar_attention BEGIN SELECT RAISE(ABORT,'attention rebuilt'); END`
			if tc.noWrite {
				// An unchanged envelope must not write the attention row at all.
				triggers += `; CREATE TRIGGER reject_fold BEFORE UPDATE ON sidebar_attention BEGIN SELECT RAISE(ABORT,'attention written'); END`
			}
			if _, err := d.db.Exec(triggers); err != nil {
				t.Fatal(err)
			}
			batch := StreamBatch{Key: Key{InstanceID: "first", SessionID: "session"}}
			if tc.messages == nil {
				// A live feed carries the unchanged envelope with its delta.
				batch.Messages = []Message{attentionSeed("a1", 120)}
				batch.Parts = []Part{{ID: "p2", MessageID: "a1", Kind: "text", Text: "delta", TextPresent: true}}
			} else {
				batch.Messages = tc.messages()
			}
			if _, err := d.ApplyStream(t.Context(), StreamUpdate{InstanceID: "first", Checkpoint: CheckpointUpdate{Stream: "events", Cursor: "1"}, Batches: []StreamBatch{batch}}); err != nil {
				t.Fatalf("stream commit rebuilt attention: %v", err)
			}
			assertAttention(t, d, tc.wantTurn, tc.want)
			dropAttentionTrigger(t, d)
			assertAttentionParity(t, d, batch.Key)
		})
	}
}

// Contributions that shrink - hidden, deleted or corrected messages - can
// remove the stored maximum. Those cases must route to the full rebuild, and
// a fold must never inflate attention after them.
func TestStreamAttentionShrinkRebuildsAndMatchesParity(t *testing.T) {
	hide := func(m Message) Message { m.ConversationVisible = false; return m }
	flagged := func(m Message) Message { m.Extensions = json.RawMessage(`{"metadata":{"summary":true}}`); return m }
	for _, tc := range []struct {
		name            string
		messages        []Message
		removed         []string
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

// One batch may lower one message's contribution while another contribution
// overtakes it. The aggregate did not shrink, so folding stays exact.
func TestStreamAttentionNetIncreaseBatchFolds(t *testing.T) {
	d := openTestDB(t)
	b := attentionFixture()
	b.Messages = append(b.Messages, attentionUser("u1", 200))
	commit(t, d, b)
	if _, err := d.db.Exec(`CREATE TRIGGER reject_rebuild BEFORE INSERT ON sidebar_attention BEGIN SELECT RAISE(ABORT,'attention rebuilt'); END`); err != nil {
		t.Fatal(err)
	}
	hidden := attentionUser("u1", 200)
	hidden.ConversationVisible = false
	batch := []Message{hidden, attentionUser("u2", 400)}
	if _, err := d.ApplyStream(t.Context(), StreamUpdate{InstanceID: "first", Checkpoint: CheckpointUpdate{Stream: "events", Cursor: "1"}, Batches: []StreamBatch{
		{Key: b.Session.Key, Messages: batch},
	}}); err != nil {
		t.Fatalf("net-increase batch rebuilt attention: %v", err)
	}
	assertAttention(t, d, 120, 400)
	dropAttentionTrigger(t, d)
	assertAttentionParity(t, d, b.Session.Key)
}

// Every stream batch shape must leave attention equal to a full rebuild over
// the retained history.
func TestStreamAttentionParityAcrossBatchShapes(t *testing.T) {
	move := func(m Message) Message { m.CompletedAt = 5*3600000 + 120; return m } // hour-bucket move
	for _, tc := range []struct {
		name     string
		messages func() []Message
		removed  []string
		parts    bool
		session  bool
	}{
		{"append user prompt", func() []Message {
			return []Message{{ID: "u2", Role: "user", CreatedAt: 500, ConversationVisible: true}}
		}, nil, false, false},
		{"append terminal turn", func() []Message {
			return []Message{{ID: "a2", Role: "assistant", CreatedAt: 400, CompletedAt: 6*3600000, Finish: "stop", ConversationVisible: true}}
		}, nil, false, false},
		{"append error row", func() []Message {
			return []Message{{ID: "a2", Role: "assistant", CreatedAt: 500, HasError: true, ConversationVisible: true}}
		}, nil, false, false},
		{"append hidden row", func() []Message {
			return []Message{{ID: "h2", Role: "user", CreatedAt: 900}}
		}, nil, false, false},
		{"completion crosses hour", func() []Message { return []Message{move(attentionSeed("a1", 120))} }, nil, false, false},
		{"unchanged envelope", func() []Message { return []Message{attentionSeed("a1", 120)} }, nil, false, false},
		{"changed envelope unchanged attention", func() []Message {
			m := attentionSeed("a1", 120)
			m.Cost = 1
			return []Message{m}
		}, nil, false, false},
		{"session metadata only", nil, nil, false, true},
		{"part delta only", nil, nil, true, false},
		{"remove assistant turn", nil, []string{"a1"}, false, false},
		{"remove and append", func() []Message {
			return []Message{{ID: "u2", Role: "user", CreatedAt: 500, ConversationVisible: true}}
		}, []string{"a1"}, false, false},
		{"mixed batch", func() []Message {
			return []Message{
				attentionSeed("a1", 130),
				{ID: "u2", Role: "user", CreatedAt: 500, ConversationVisible: true},
				{ID: "a2", Role: "assistant", CreatedAt: 400, CompletedAt: 450, Finish: "tool-calls", ConversationVisible: true},
			}
		}, nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := openTestDB(t)
			b := attentionFixture()
			b.Messages = append(b.Messages,
				attentionUser("u1", 200),
				Message{ID: "u3", Role: "user", CreatedAt: 150, ConversationVisible: true, Position: 2},
				Message{ID: "h1", Role: "assistant", CreatedAt: 700, CompletedAt: 800, Finish: "stop"},
			)
			commit(t, d, b)
			key := b.Session.Key
			batch := StreamBatch{Key: key}
			if tc.messages != nil {
				batch.Messages = tc.messages()
			}
			batch.RemovedMessages = tc.removed
			if tc.parts {
				batch.Parts = []Part{{ID: "p2", MessageID: "a1", Kind: "text", Text: "delta", TextPresent: true}}
			}
			if tc.session {
				s := b.Session
				s.UpdatedAt++
				batch.Session = &s
			}
			if _, err := d.ApplyStream(t.Context(), StreamUpdate{InstanceID: "first", Checkpoint: CheckpointUpdate{Stream: "events", Cursor: "1"}, Batches: []StreamBatch{batch}}); err != nil {
				t.Fatal(err)
			}
			assertAttentionParity(t, d, key)
		})
	}
}

// A stored row can undercount from an earlier era or a lost row. The fold
// only notices staleness through touched messages, so their old contribution
// exceeding the stored maxima must route to the rebuild - which then recovers
// untouched larger maxima as well - and a deleted row must be recreated.
func TestStreamAttentionStaleUndercountRepairsThroughRebuild(t *testing.T) {
	for _, tc := range []struct{ name, corrupt, want string }{
		{"stale undercount", `UPDATE sidebar_attention SET last_turn_completed_at=0,last_user_prompt_at=0`, "120|100"},
		{"missing row", `DELETE FROM sidebar_attention`, "120|100"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := openTestDB(t)
			commit(t, d, attentionFixture())
			if _, err := d.db.Exec(tc.corrupt); err != nil {
				t.Fatal(err)
			}
			// Touching a1 exposes the undercount: its old contribution already
			// exceeds the stored maxima. The envelope change itself is neutral.
			m := attentionSeed("a1", 120)
			m.Cost = 1
			if _, err := d.ApplyStream(t.Context(), StreamUpdate{InstanceID: "first", Checkpoint: CheckpointUpdate{Stream: "events", Cursor: "1"}, Batches: []StreamBatch{
				{Key: Key{InstanceID: "first", SessionID: "session"}, Messages: []Message{m}},
			}}); err != nil {
				t.Fatal(err)
			}
			assertAttention(t, d, 120, 100)
			if got := attentionTable(t, d); len(got) != 1 || !strings.HasSuffix(got[0], tc.want) {
				t.Fatalf("attention rows=%v want suffix %q", got, tc.want)
			}
			assertAttentionParity(t, d, Key{InstanceID: "first", SessionID: "session"})
		})
	}
}

// The fold statement must seek the batch's message identities, never scan a
// session's retained history; the rebuild statement documents that scan.
func TestSidebarAttentionPlanUsesMessageIdentitySeek(t *testing.T) {
	d := openTestDB(t)
	plan := func(query string, args ...any) string {
		t.Helper()
		rows, err := d.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var lines []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, detail)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return strings.Join(lines, "\n")
	}
	fold := plan(sidebarAttentionContributions, `["m1","m2"]`, "first", "session")
	if !strings.Contains(fold, "SEARCH m USING INDEX sqlite_autoindex_message_1") || !strings.Contains(fold, "id=?") ||
		strings.Contains(fold, "SCAN m") || strings.Contains(fold, "message_page") || strings.Contains(fold, "message_conversation_page") {
		t.Fatalf("attention fold scans instead of seeking batch identities:\n%s", fold)
	}
	rebuild := plan(`SELECT s.instance_id,s.id FROM session s LEFT JOIN message m ON m.instance_id=s.instance_id AND m.session_id=s.id
	 WHERE s.instance_id=? AND s.id=? GROUP BY s.instance_id,s.id`, "first", "session")
	if strings.Contains(rebuild, "sqlite_autoindex_message_1") {
		t.Fatalf("expected the rebuild to keep its documented session-wide message walk:\n%s", rebuild)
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

func dropAttentionTrigger(t *testing.T, d *DB) {
	t.Helper()
	if _, err := d.db.Exec(`DROP TRIGGER reject_rebuild; DROP TRIGGER IF EXISTS reject_fold`); err != nil {
		t.Fatal(err)
	}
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
