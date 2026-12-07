package statev2

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
)

// Partial commits refresh only the messages they touch. The result must equal
// a full rebuild across appends, edits that move hour buckets, part-only
// changes and metadata-only batches.
func TestPartialCommitAnalyticsMatchRebuild(t *testing.T) {
	d := openTestDB(t)
	s := Session{Key: Key{InstanceID: "first", SessionID: "history"}, Title: "history", Directory: "/repo", CreatedAt: 1, UpdatedAt: 2, Extensions: json.RawMessage(`{}`)}
	at := func(i int) int64 { return int64(i) * 1_700_000 } // spans many hour buckets
	message := func(i int) Message {
		role := "assistant"
		if i%4 == 0 {
			role = "user"
		}
		return Message{ID: fmt.Sprintf("m%03d", i), Position: int64(i), Role: role, CreatedAt: at(i), CompletedAt: at(i) + 5000, ConversationVisible: true,
			Extensions: json.RawMessage(fmt.Sprintf(`{"role":%q,"finish":"stop","modelID":"m%d","providerID":"p","time":{"created":%d,"completed":%d},"tokens":{"input":%d,"output":%d,"cache":{"read":3,"write":4}},"cost":0.5}`,
				role, i%3, at(i), at(i)+5000, i, i*2))}
	}
	tool := func(i int, name string, end int64) Part {
		return Part{ID: fmt.Sprintf("m%03d-tool", i), MessageID: fmt.Sprintf("m%03d", i), Position: 1, Kind: "tool",
			Extensions: json.RawMessage(fmt.Sprintf(`{"tool":%q,"state":{"status":"completed","time":{"start":%d,"end":%d}}}`, name, at(i)+100, end))}
	}
	base := Batch{Session: s, Complete: true}
	for i := range 40 {
		base.Messages = append(base.Messages, message(i))
		base.Parts = append(base.Parts, tool(i, "bash", at(i)+900))
	}
	revision := commit(t, d, base).Revision
	apply := func(b Batch) {
		t.Helper()
		b.Session, b.ExpectedRevision = s, revision
		revision = commit(t, d, b).Revision
	}
	for i := 40; i < 60; i++ {
		apply(Batch{Messages: []Message{message(i)}, Parts: []Part{tool(i, "bash", at(i)+900)}})
	}
	edited := message(5)
	edited.CreatedAt += 7_200_000
	edited.Extensions = json.RawMessage(`{"role":"assistant","finish":"error","tokens":{"input":999,"output":1},"cost":3}`)
	apply(Batch{Messages: []Message{edited}})
	apply(Batch{Parts: []Part{tool(7, "question", at(7)+90000)}})
	s.Title = "renamed"
	apply(Batch{})

	tables := []string{"analytics_fact", "analytics_hour", "analytics_question", "analytics_session"}
	got := map[string][]string{}
	for _, table := range tables {
		got[table] = tableRows(t, d.db.Query, table)
	}
	tx, err := d.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := rebuildAnalyticsSummary(t.Context(), tx, s.Key); err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		want := tableRows(t, tx.Query, table)
		if len(want) == 0 {
			t.Fatalf("%s: rebuild produced no rows", table)
		}
		if strings.Join(got[table], "\n") != strings.Join(want, "\n") {
			t.Errorf("%s after partial commits:\n%s\nfull rebuild:\n%s", table, strings.Join(got[table], "\n"), strings.Join(want, "\n"))
		}
	}
}

func tableRows(t *testing.T, query func(string, ...any) (*sql.Rows, error), table string) []string {
	t.Helper()
	rows, err := query("SELECT * FROM " + table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		values := make([]any, len(columns))
		targets := make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprint(values...))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}
