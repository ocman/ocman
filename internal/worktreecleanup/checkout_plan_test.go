package worktreecleanup

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/hostsvc"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// traceSQL records the SQL of databases that are opened after it.
func traceSQL(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(previous); _ = provider.Shutdown(context.Background()) })
	return exporter
}

// historyPlan explains a statement without knowing its parameters.
func historyPlan(t *testing.T, conn *sql.DB, statement string) []string {
	t.Helper()
	var args []any
	for range 8 {
		rows, err := conn.Query("EXPLAIN QUERY PLAN "+statement, args...)
		if err != nil {
			args = append(args, "[]")
			continue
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
		return plan
	}
	t.Fatalf("cannot explain %s", statement)
	return nil
}

// Both checks run while work on the checkout waits, so neither may walk the
// message facts of sessions that do not use it.
func TestCheckoutChecksReadOnlyFactsOfTheirSessions(t *testing.T) {
	for name, admit := range map[string]func(*storedFixture, string) (func(), error){
		"cleanup": func(f *storedFixture, id string) (func(), error) {
			_, release, err := f.m.AdmitCleanup(t.Context(), hostsvc.CleanupWorktreeRequest{
				WorktreeCheckpoint: hostsvc.WorktreeCheckpoint{Project: "/projects/repo", Path: testPath, Branch: "retained", Head: "abc"},
				Sessions:           []hostsvc.WorktreeSessionCheck{{Platform: "gone", SessionID: id, TimeUpdated: 30}}})
			return release, err
		},
		"removal": func(f *storedFixture, _ string) (func(), error) {
			_, release, err := f.m.AdmitRemoval(t.Context(), hostsvc.WorktreeRemovalRequest{Path: testPath})
			return release, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			exporter := traceSQL(t)
			f, id := newStoredFixture(t)
			for i := range 3 {
				f.add(t, "gone", fmt.Sprintf("other-%d", i), "", "/projects/repo")
			}
			exporter.Reset()
			release, err := admit(f, id)
			if err != nil {
				t.Fatal(err)
			}
			release()
			spans := exporter.GetSpans()
			conn, err := sql.Open("sqlite", f.stored.History.FilePath())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			read := 0
			for _, span := range spans {
				for _, attr := range span.Attributes {
					statement := attr.Value.String()
					if !strings.Contains(statement, "FROM") || !strings.Contains(statement, "analytics_fact") {
						continue
					}
					for _, detail := range historyPlan(t, conn, statement) {
						if !strings.HasPrefix(detail, "SEARCH f ") && !strings.Contains(detail, "analytics_fact") {
							continue
						}
						read++
						if !strings.Contains(detail, "instance_id=? AND session_id=?") {
							t.Errorf("reads facts of the whole instance: %s", detail)
						}
					}
				}
			}
			if read == 0 {
				t.Error("found no read of message facts")
			}
		})
	}
}
