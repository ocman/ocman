package statev2

import (
	"fmt"
	"strings"
	"testing"
)

// longAnalyticsSession commits count messages one minute apart, so each hour
// holds only a few of them, as in a real session.
func longAnalyticsSession(tb testing.TB, d *DB, count int) (Batch, int64) {
	tb.Helper()
	b := Batch{Session: *streamSession("history"), Complete: true}
	for i := range count {
		at := int64(i+1) * 60_000
		b.Messages = append(b.Messages, Message{ID: fmt.Sprintf("m%d", i), Position: int64(i), Role: "assistant", Model: "anthropic/model",
			CreatedAt: at, CompletedAt: at + 10, Finish: "stop", ConversationVisible: true})
	}
	result, err := d.Commit(tb.Context(), b)
	if err != nil {
		tb.Fatal(err)
	}
	return b, result.Revision
}

// Refreshing named messages must seek them and their hours, never walk every
// message of the session.
func TestAnalyticsRefreshSeeksChangedRows(t *testing.T) {
	d := openTestDB(t)
	b, _ := longAnalyticsSession(t, d, 200)
	tx, err := d.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	scope, err := analyticsScope(t.Context(), tx, b.Session.Key, []string{"m199"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, query string
		args        []any
		seeks       []string
	}{
		{"changed hours", analyticsChangedHours, scope.args, []string{"SEARCH f USING PRIMARY KEY (instance_id=? AND session_id=? AND id=?)", "SEARCH m USING INDEX sqlite_autoindex_analytics_message_1 (instance_id=? AND session_id=? AND id=?)"}},
		{"messages", scope.messagesQuery(), scope.args, []string{"(instance_id=? AND session_id=? AND id=?)"}},
		{"hours", scope.hoursInsert(), scope.hourArgs, []string{"analytics_fact_hour (instance_id=? AND session_id=? AND <expr>=?)"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := tx.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+tc.query, tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var plan []string
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				plan = append(plan, detail)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			for _, seek := range tc.seeks {
				if !strings.Contains(strings.Join(plan, "\n"), seek) {
					t.Errorf("plan does not seek %q:\n%s", seek, strings.Join(plan, "\n"))
				}
			}
		})
	}
}

// Measures a whole commit that changes one message of a long session.
func BenchmarkCommitOneChangedMessage(b *testing.B) {
	for _, count := range []int{1000, 4000, 16000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			d, err := Open(b.TempDir() + "/conversation.db")
			if err != nil {
				b.Fatal(err)
			}
			defer d.Close()
			if err := d.RegisterInstance(b.Context(), Instance{ID: "first", OwnerID: "owner", Platform: "claudecode", SourceKey: "fixture"}); err != nil {
				b.Fatal(err)
			}
			batch, revision := longAnalyticsSession(b, d, count)
			last := batch.Messages[count-1]
			for b.Loop() {
				last.CompletedAt++
				result, err := d.Commit(b.Context(), Batch{Session: batch.Session, ExpectedRevision: revision, Messages: []Message{last}})
				if err != nil {
					b.Fatal(err)
				}
				revision = result.Revision
			}
		})
	}
}
