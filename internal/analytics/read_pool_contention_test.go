package analytics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSubscriptionHistoryHandler_ReadsWhileWriterIsOccupied(t *testing.T) {
	m := historyModule(t)
	now := time.Now().Truncate(time.Second)

	if _, err := m.deps.Store.SQL().ExecContext(
		t.Context(),
		`INSERT INTO subscription_usage_samples VALUES ('codex', ?, '{"id":"codex","status":"ok","windows":[]}')`,
		now.Add(-time.Minute).UnixMilli(),
	); err != nil {
		t.Fatalf("seed subscription usage: %v", err)
	}

	// Occupy the single writer connection with an open write transaction.
	tx, err := m.deps.Store.SQL().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatalf("begin writer tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(
		t.Context(),
		`INSERT INTO subscription_usage_samples VALUES ('uncommitted', ?, '{"id":"uncommitted","status":"ok","windows":[]}')`,
		now.UnixMilli(),
	); err != nil {
		t.Fatalf("writer insert: %v", err)
	}

	// Call the production HTTP handler with a bounded context while the writer
	// transaction is held. If the handler used Store.SQL() instead of
	// ReadOnlySQL(), this request would block until the context deadline.
	readCtx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/provider-usage/history?days=7", nil).WithContext(readCtx)
	rec := httptest.NewRecorder()
	routes(m).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/provider-usage/history status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Samples []json.RawMessage `json:"samples"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode history response: %v", err)
	}
	body := rec.Body.String()
	if len(payload.Samples) != 1 || !strings.Contains(body, `"codex"`) || strings.Contains(body, `"uncommitted"`) {
		t.Fatalf("got body %s, want only committed codex sample", body)
	}
}
