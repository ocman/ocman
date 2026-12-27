package statev2

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// snapshotFixture is a complete snapshot of n messages, each with one
// searchable text part and one archivable tool part.
func snapshotFixture(n int) Batch {
	b := Batch{Complete: true, Session: Session{Key: Key{InstanceID: "first", SessionID: "history"}, Title: "history", Directory: "/repo", CreatedAt: 1, UpdatedAt: 2}}
	for i := range n {
		id := fmt.Sprintf("m%05d", i)
		b.Messages = append(b.Messages, Message{ID: id, Position: int64(i), Role: "assistant", Model: "model", CreatedAt: int64(i + 1), CompletedAt: int64(i + 2),
			Cost: 0.25, TokensInput: 3, ConversationVisible: true, Extensions: json.RawMessage(`{"role":"assistant","finish":"stop"}`)})
		b.Parts = append(b.Parts,
			Part{ID: "text", MessageID: id, Kind: "text", Text: fmt.Sprintf("searchable words %05d", i), TextPresent: true},
			Part{ID: "tool", MessageID: id, Position: 1, Kind: "tool",
				Extensions: json.RawMessage(`{"tool":"bash","state":{"status":"completed","output":"` + strings.Repeat("o", 100) + `"}}`)})
	}
	return b
}

// countContentWrites installs triggers that log each row write to retained
// content and its search documents. The returned function drains the log.
func countContentWrites(t *testing.T, d *DB) func() map[string]int {
	t.Helper()
	if _, err := d.db.Exec(`CREATE TABLE test_writes(name TEXT)`); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"message", "part", "session_search_doc"} {
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			if _, err := d.db.Exec(fmt.Sprintf(`CREATE TRIGGER test_%s_%s AFTER %s ON %s BEGIN INSERT INTO test_writes VALUES('%s'); END`, table, op, op, table, table)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return func() map[string]int {
		t.Helper()
		got := map[string]int{}
		rows, err := d.db.Query(`SELECT name,count(*) FROM test_writes GROUP BY name`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var n int
			if err := rows.Scan(&name, &n); err != nil {
				t.Fatal(err)
			}
			got[name] = n
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if _, err := d.db.Exec(`DELETE FROM test_writes`); err != nil {
			t.Fatal(err)
		}
		return got
	}
}

func assertWrites(t *testing.T, got map[string]int, message, part, docs int) {
	t.Helper()
	if got["message"] != message || got["part"] != part || got["session_search_doc"] != docs {
		t.Fatalf("row writes %v; want message=%d part=%d session_search_doc=%d", got, message, part, docs)
	}
}

func visibleContent(t *testing.T, d *DB, key Key) (messages, parts int) {
	t.Helper()
	got := read(t, d, key)
	for _, m := range got.Messages {
		if !m.SourceDeleted {
			messages++
		}
	}
	for _, p := range got.Parts {
		if !p.SourceDeleted {
			parts++
		}
	}
	return messages, parts
}

func assertSearch(t *testing.T, d *DB, want map[string]int) {
	t.Helper()
	for query, n := range want {
		if got, err := d.SearchSessionText(t.Context(), "owner", query); err != nil || len(got) != n {
			t.Fatalf("%q: got %+v, %v; want %d", query, got, err, n)
		}
	}
}

func TestCompleteCommitWritesOnlyChangedContent(t *testing.T) {
	d := openTestDB(t)
	b := snapshotFixture(50)
	commit(t, d, b)
	writes := countContentWrites(t, d)

	b.ExpectedRevision++
	commit(t, d, b)
	assertWrites(t, writes(), 0, 0, 0)

	b.ExpectedRevision++
	b.Messages[7].Finish = "length"
	b.Parts[14].Text = "replacement phrase"
	commit(t, d, b)
	// A changed text part replaces its search document: one delete, one insert.
	assertWrites(t, writes(), 1, 1, 2)
	assertSearch(t, d, map[string]int{"replacement phrase": 1, "words 00007": 0, "words 00008": 1})
	if got := read(t, d, b.Session.Key); got.Messages[7].Finish != "length" {
		t.Fatalf("changed message not stored: %+v", got.Messages[7])
	}
}

func TestCompleteCommitRemovesAndRestoresContent(t *testing.T) {
	d := openTestDB(t)
	full := snapshotFixture(20)
	commit(t, d, full)
	writes := countContentWrites(t, d)

	// Drop message 3 with its parts, and only the text part of message 5.
	short := full
	short.Messages = slices.Delete(slices.Clone(full.Messages), 3, 4)
	short.Parts = slices.DeleteFunc(slices.Clone(full.Parts), func(p Part) bool {
		return p.MessageID == "m00003" || p.MessageID == "m00005" && p.ID == "text"
	})
	short.ExpectedRevision = 1
	commit(t, d, short)
	assertWrites(t, writes(), 1, 3, 2)
	assertSearch(t, d, map[string]int{"words 00003": 0, "words 00005": 0, "words 00004": 1})
	if messages, parts := visibleContent(t, d, full.Session.Key); messages != 19 || parts != 37 {
		t.Fatalf("visible after removal: %d messages, %d parts", messages, parts)
	}
	var retained int
	if err := d.db.QueryRow(`SELECT count(*) FROM part WHERE source_deleted=1 AND text='searchable words 00003'`).Scan(&retained); err != nil || retained != 1 {
		t.Fatalf("removed content was not retained: %d %v", retained, err)
	}

	// Rows already marked as removed are not written again.
	short.ExpectedRevision = 2
	commit(t, d, short)
	assertWrites(t, writes(), 0, 0, 0)

	full.ExpectedRevision = 3
	commit(t, d, full)
	assertWrites(t, writes(), 1, 3, 2)
	assertSearch(t, d, map[string]int{"words 00003": 1, "words 00005": 1})
	if messages, parts := visibleContent(t, d, full.Session.Key); messages != 20 || parts != 40 {
		t.Fatalf("visible after reappearance: %d messages, %d parts", messages, parts)
	}

	// An empty authoritative snapshot removes everything.
	empty := full
	empty.Messages, empty.Parts, empty.ExpectedRevision = nil, nil, 4
	commit(t, d, empty)
	assertSearch(t, d, map[string]int{"searchable words": 0})
	if messages, parts := visibleContent(t, d, full.Session.Key); messages != 0 || parts != 0 {
		t.Fatalf("visible after empty snapshot: %d messages, %d parts", messages, parts)
	}
}

func TestCompleteCommitKeepsExpiredOutput(t *testing.T) {
	d := openTestDB(t)
	b := snapshotFixture(3)
	commit(t, d, b)
	if r, err := d.SweepToolHistory(t.Context(), time.Now()); err != nil || r.Tools != 3 {
		t.Fatalf("sweep: %+v %v", r, err)
	}
	archived := string(read(t, d, b.Session.Key).Parts[1].Extensions)
	if !strings.Contains(archived, "ocmanOutputExpired") {
		t.Fatalf("output was not archived: %s", archived)
	}
	writes := countContentWrites(t, d)

	// The source still holds the full output; that alone is not a change.
	b.ExpectedRevision = 1
	commit(t, d, b)
	assertWrites(t, writes(), 0, 0, 0)

	// Another changed column is written without restoring the output.
	b.ExpectedRevision = 2
	b.Parts[1].Position = 9
	commit(t, d, b)
	assertWrites(t, writes(), 0, 1, 0)
	if p := read(t, d, b.Session.Key).Parts[1]; p.Position != 9 || string(p.Extensions) != archived {
		t.Fatalf("expired part: position=%d extensions=%s", p.Position, p.Extensions)
	}

	// An expired part that is no longer a tool takes the source's payload.
	b.ExpectedRevision = 3
	b.Parts[3].Kind = "text"
	b.Parts[3].Text = "now plain text"
	commit(t, d, b)
	if p := read(t, d, b.Session.Key).Parts[3]; string(p.Extensions) != string(b.Parts[3].Extensions) {
		t.Fatalf("replaced part kept archived payload: %s", p.Extensions)
	}
}

// Every stored column must take part in the change check, or a snapshot that
// changes only that column would be dropped.
func TestCompleteCommitStoresEveryChangedColumn(t *testing.T) {
	d := openTestDB(t)
	b := snapshotFixture(1)
	commit(t, d, b)
	m, p := &b.Messages[0], &b.Parts[0]
	for i, change := range []func(){
		func() { m.Position++ },
		func() { m.Role = "user" },
		func() { m.Model = "other" },
		func() { m.CreatedAt++ },
		func() { m.CompletedAt++ },
		func() { m.Extensions = json.RawMessage(`{"changed":true}`) },
		func() { m.Provider = "provider" },
		func() { m.Cost++ },
		func() { m.TokensInput++ },
		func() { m.TokensOutput++ },
		func() { m.TokensReasoning++ },
		func() { m.TokensCacheRead++ },
		func() { m.TokensCacheWrite++ },
		func() { m.Finish = "length" },
		func() { m.HasError = true },
		func() { m.ErrorName = "error" },
		func() { m.Agent = "agent" },
		func() { p.Position += 5 },
		func() { p.Text = "" },
		func() { p.TextPresent = false },
		func() { p.CreatedAt++ },
		func() { p.Extensions = json.RawMessage(`{"changed":true}`) },
		func() { p.Kind = "reasoning" },
		func() { p.SourceDeleted = true },
		func() { p.SourceDeleted = false },
		func() { m.ConversationVisible = false },
		func() { m.ConversationVisible = true },
		func() { m.SourceDeleted = true },
	} {
		change()
		b.ExpectedRevision++
		commit(t, d, b)
		var stored int
		if err := d.db.QueryRow(`SELECT count(*) FROM message WHERE id=? AND (position,role,model,created_at,completed_at,source_deleted,extensions,provider,cost,
			tokens_input,tokens_output,tokens_reasoning,tokens_cache_read,tokens_cache_write,finish,has_error,error_name,agent,conversation_visible)=
			(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, m.ID, m.Position, m.Role, m.Model, m.CreatedAt, m.CompletedAt, m.SourceDeleted, string(m.Extensions), m.Provider, m.Cost,
			m.TokensInput, m.TokensOutput, m.TokensReasoning, m.TokensCacheRead, m.TokensCacheWrite, m.Finish, m.HasError, m.ErrorName, m.Agent, m.ConversationVisible).Scan(&stored); err != nil || stored != 1 {
			t.Fatalf("change %d: message not stored: %v", i, err)
		}
		if err := d.db.QueryRow(`SELECT count(*) FROM part WHERE id=? AND (position,kind,text,source_deleted,extensions,created_at,text_present)=(?,?,?,?,?,?,?)`,
			p.ID, p.Position, p.Kind, p.Text, p.SourceDeleted, jsonValue(p.Extensions), p.CreatedAt, p.TextPresent).Scan(&stored); err != nil || stored != 1 {
			t.Fatalf("change %d: part not stored: %v", i, err)
		}
	}
}

// BenchmarkCompleteCommit recommits a long session with one changed message,
// as a history resync does.
func BenchmarkCompleteCommit(b *testing.B) {
	d, err := Open(b.TempDir() + "/conversation.db")
	if err != nil {
		b.Fatal(err)
	}
	defer d.Close()
	if err := d.RegisterInstance(b.Context(), Instance{ID: "first", OwnerID: "owner", Platform: "opencode", SourceKey: "fixture"}); err != nil {
		b.Fatal(err)
	}
	batch := snapshotFixture(3000)
	if _, err := d.Commit(b.Context(), batch); err != nil {
		b.Fatal(err)
	}
	changes := func() (n int64) {
		if err := d.db.QueryRow(`SELECT total_changes()`).Scan(&n); err != nil {
			b.Fatal(err)
		}
		return n
	}
	before := changes()
	b.ResetTimer()
	for i := range b.N {
		batch.ExpectedRevision++
		batch.Parts[3000].Text = fmt.Sprintf("changed words %d", i)
		if _, err := d.Commit(b.Context(), batch); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(changes()-before)/float64(b.N), "rows/op")
}

// BenchmarkCompleteCommitRemoval commits a snapshot that drops half of a long
// session, as a revert does.
func BenchmarkCompleteCommitRemoval(b *testing.B) {
	for _, n := range []int{1000, 2000, 4000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.StopTimer()
			d, err := Open(b.TempDir() + "/conversation.db")
			if err != nil {
				b.Fatal(err)
			}
			defer d.Close()
			if err := d.RegisterInstance(b.Context(), Instance{ID: "first", OwnerID: "owner", Platform: "opencode", SourceKey: "fixture"}); err != nil {
				b.Fatal(err)
			}
			full := snapshotFixture(n)
			half := full
			half.Messages, half.Parts = full.Messages[:n/2], full.Parts[:n]
			for i := range b.N {
				full.ExpectedRevision = int64(2 * i)
				if _, err := d.Commit(b.Context(), full); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
				half.ExpectedRevision = int64(2*i + 1)
				if _, err := d.Commit(b.Context(), half); err != nil {
					b.Fatal(err)
				}
				b.StopTimer()
			}
		})
	}
}
