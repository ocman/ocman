package sidebar

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Keep the previous, logically equivalent query available for skew comparisons.
func inventoryDrivenSQL(query string) string {
	return strings.ReplaceAll(query, "\n AND c.native_id<>''", "")
}

func sparseArgs(count bool) []any {
	raw, _ := json.Marshal([]Scope{{Owner: "owner", Platform: "test", Source: "source", Generation: "g"}})
	args := []any{string(raw), "[]", time.Now().UnixMilli(), "owner", "", ""}
	if !count {
		args = append(args, 0, 0)
	}
	args = append(args, "", "", "", "")
	if !count {
		args = append(args, 50, 0)
	}
	return args
}

func drainQuery(t testing.TB, r *Reader, query string, args []any) [][]any {
	t.Helper()
	rows, err := r.db.QueryContext(t.Context(), query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out [][]any
	for rows.Next() {
		values := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		out = append(out, values)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func seedSparseObservations(t testing.TB, historyPath string, n int) {
	t.Helper()
	conn, err := sql.Open("sqlite", historyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Exec(`INSERT OR REPLACE INTO sidebar_connection(owner_id,platform,source_key,generation,expires_at) VALUES ('owner','test','source','g',?)`, time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`DELETE FROM sidebar_observation;
 INSERT INTO sidebar_observation(owner_id,platform,source_key,generation,native_id,status,resets_at,pending_permission,pending_question,background_tasks,background_services)
 SELECT 'owner','test','source','g',printf('native-%d',updated_at),'busy',0,updated_at%10=0,0,0,0 FROM session_sidebar WHERE updated_at<=?`, n); err != nil {
		t.Fatal(err)
	}
}

// Isolated compact inventories with no live rows, 100 live rows, or a fully
// live inventory; every tenth observation has a pending permission prompt.
// This measures SQL plus identical result draining, not total application CPU.
func BenchmarkSparseSidebar(b *testing.B) {
	for _, size := range []int{1000, 10000} {
		b.Run(fmt.Sprintf("sessions%d", size), func(b *testing.B) {
			r, _, history := sidebarInventory(b, size)
			for _, n := range []int{0, 100, size} {
				seedSparseObservations(b, history.FilePath(), n)
				for _, count := range []bool{false, true} {
					query, name := selectSessions, "page50"
					if count {
						query, name = countRunning, "count"
					}
					for _, old := range []bool{true, false} {
						sqlQuery, label := query, "current"
						if old {
							sqlQuery, label = inventoryDrivenSQL(query), "previous"
						}
						b.Run(fmt.Sprintf("%s/%s/live%d", label, name, n), func(b *testing.B) {
							args := sparseArgs(count)
							b.ReportAllocs()
							for b.Loop() {
								drainQuery(b, r, sqlQuery, args)
							}
						})
					}
				}
			}
		})
	}
}

// Compare persisted statistics in a disposable import-sized fixture. This is
// evidence for future maintenance policy, not request-time or startup ANALYZE.
func BenchmarkSparseSidebarAnalyzed(b *testing.B) {
	r, core, history := sidebarInventory(b, 10000)
	seedSparseObservations(b, history.FilePath(), 100)
	if _, err := core.SQL().Exec(`ANALYZE`); err != nil {
		b.Fatal(err)
	}
	conn, err := sql.Open("sqlite", history.FilePath())
	if err != nil {
		b.Fatal(err)
	}
	if _, err := conn.Exec(`ANALYZE`); err != nil {
		_ = conn.Close()
		b.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		b.Fatal(err)
	}
	for _, count := range []bool{false, true} {
		query, name := selectSessions, "page50"
		if count {
			query, name = countRunning, "count"
		}
		b.Run(name, func(b *testing.B) {
			args := sparseArgs(count)
			previous := inventoryDrivenSQL(query)
			var oldTime, newTime time.Duration
			iteration := 0
			measure := func(sqlQuery string) time.Duration {
				start := time.Now()
				drainQuery(b, r, sqlQuery, args)
				return time.Since(start)
			}
			for b.Loop() {
				// Alternate paired reads to reduce shared-host load/order bias.
				if iteration%2 == 0 {
					oldTime += measure(previous)
					newTime += measure(query)
				} else {
					newTime += measure(query)
					oldTime += measure(previous)
				}
				iteration++
			}
			b.ReportMetric(float64(oldTime.Nanoseconds())/float64(iteration), "previous-ns/query")
			b.ReportMetric(float64(newTime.Nanoseconds())/float64(iteration), "current-ns/query")
		})
	}
}
