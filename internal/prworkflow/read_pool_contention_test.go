package prworkflow

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/module/moduletest"
)

func TestListPullRequests_UsesReadPoolUnderWriterContention(t *testing.T) {
	x := newFixture(t)
	x.link(t)

	// Hold the single SQLite writer connection in an open write transaction.
	writerConn, err := x.m.d.DB.SQL().Conn(t.Context())
	if err != nil {
		t.Fatalf("acquire writer conn: %v", err)
	}
	defer func() {
		_, _ = writerConn.ExecContext(context.Background(), "ROLLBACK")
		_ = writerConn.Close()
	}()
	if _, err := writerConn.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("BEGIN IMMEDIATE: %v", err)
	}

	reqCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/session/s1/pull-requests", nil).WithContext(reqCtx)
	w := httptest.NewRecorder()
	moduletest.Mount(x.m).ServeHTTP(w, req)

	if reqCtx.Err() != nil {
		t.Fatal("listing waited for the SQLite writer until the request expired")
	}
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var resp struct {
		PullRequests []Link `json:"pullRequests"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.PullRequests) != 1 || resp.PullRequests[0].Number != 42 {
		t.Fatalf("pullRequests = %+v, want 1 link for PR #42", resp.PullRequests)
	}
}
