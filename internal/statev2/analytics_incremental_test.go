package statev2

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

func TestIncrementalSummariesMatchFullRepair(t *testing.T) {
	d := openTestDB(t)
	b := fixture("first")
	b.Checkpoint = nil
	commit(t, d, b)
	message := b.Messages[0]
	message.CreatedAt = 7200010
	message.Extensions = json.RawMessage(`{"role":"assistant","cost":0.25,"tokens":{"input":10,"output":20},"time":{"created":7200010,"completed":7201010},"finish":"stop"}`)
	next := message
	next.ID, next.CreatedAt, next.Position = "next", 10800000, 1
	part := Part{ID: "question", MessageID: message.ID, Kind: "tool", Extensions: json.RawMessage(`{"tool":"question","state":{"time":{"start":7200010,"end":7200200}}}`)}
	metadata := b.Session
	metadata.Title, metadata.Subagent = "new title", true
	updates := []StreamBatch{
		{Key: b.Session.Key, Messages: []Message{message}, Parts: []Part{part}},
		{Key: b.Session.Key, Messages: []Message{next}},
		{Key: b.Session.Key, RemovedParts: []PartRef{{MessageID: message.ID, ID: part.ID}}},
		{Key: b.Session.Key, RemovedMessages: []string{message.ID}},
		{Session: &metadata},
		{Key: b.Session.Key, RemovedMessages: []string{next.ID}},
	}
	read := func() map[string]string {
		t.Helper()
		result := map[string]string{}
		for _, table := range []string{"analytics_fact", "analytics_hour", "analytics_question", "analytics_session"} {
			rows, err := d.db.Query(`SELECT * FROM ` + table + ` ORDER BY 1,2,3`)
			if err != nil {
				t.Fatal(err)
			}
			cols, _ := rows.Columns()
			var records [][]any
			for rows.Next() {
				values, pointers := make([]any, len(cols)), make([]any, len(cols))
				for i := range values {
					pointers[i] = &values[i]
				}
				if err := rows.Scan(pointers...); err != nil {
					t.Fatal(err)
				}
				records = append(records, values)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			rows.Close()
			raw, _ := json.Marshal(records)
			result[table] = string(raw)
		}
		return result
	}
	for i, update := range updates {
		cursor := fmt.Sprint(i + 1)
		prior := ""
		if i > 0 {
			prior = fmt.Sprint(i)
		}
		if _, err := d.ApplyStream(t.Context(), StreamUpdate{InstanceID: b.Session.InstanceID, Checkpoint: CheckpointUpdate{Stream: "live", ExpectedCursor: prior, Cursor: cursor}, Batches: []StreamBatch{update}}); err != nil {
			t.Fatal(err)
		}
		got := read()
		var tx *sql.Tx
		tx, err := d.db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := rebuildAnalyticsSummary(t.Context(), tx, b.Session.Key); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if want := read(); !reflect.DeepEqual(got, want) {
			t.Fatalf("update %d diverges from repair:\ngot %v\nwant %v", i, got, want)
		}
	}
}
