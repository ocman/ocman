package analytics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/pricing"
)

func TestAnalyticsDateWindow(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/?days=7&from=2024-02-29&to=2024-02-29&group=agent&order=duration&search=repo", nil)
	opts := metricsOptions(r)
	start := time.Date(2024, 2, 29, 0, 0, 0, 0, time.Local)
	if opts.Since != start.UnixMilli() || opts.Until != start.AddDate(0, 0, 1).UnixMilli() || opts.Days != 0 || opts.Group != "agent" {
		t.Fatalf("window options: %+v", opts)
	}
	for _, query := range []string{"from=invalid", "to=2026-01-01", "from=2026-01-02&to=2026-01-01"} {
		from, to := elapsedWindow(httptest.NewRequest(http.MethodGet, "/?"+query, nil))
		if from != to || to == 0 {
			t.Errorf("invalid %q must select an empty window, got %d..%d", query, from, to)
		}
	}
}

// The usage views pass model/dir/day filters straight through; assert
// they stay 200 with an empty database rather than pinning SQL shapes.
func TestUsageRoutesFilterParams(t *testing.T) {
	f := newFixture(t)
	queries := []string{
		"",
		"?days=0",
		"?days=7&model=anthropic/claude",
		"?since=1700000000000&dir=" + url.QueryEscape("/tmp/project"),
		"?limit=abc&offset=abc&sessionLimit=5&sessionOffset=1&projectLimit=5&projectOffset=1",
	}
	for _, path := range []string{"/api/activity", "/api/models", "/api/hourly", "/api/hourly-tokens", "/api/metrics"} {
		for _, q := range queries {
			if rec := f.serve(http.MethodGet, path+q, ""); rec.Code != http.StatusOK {
				t.Errorf("%s%s: got %d, want 200: %s", path, q, rec.Code, rec.Body.String())
			}
		}
	}
}

func decode(t *testing.T, rec *httptest.ResponseRecorder, dst any) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
		t.Fatalf("invalid JSON: %v (%s)", err, rec.Body.String())
	}
}

func TestCalcCost(t *testing.T) {
	mux := routes(newTestModule(Deps{}))
	table := pricing.Load()
	tests := []struct {
		name     string
		body     string
		wantCode int
		want     float64
	}{
		{"malformed json", "{", http.StatusBadRequest, 0},
		{"empty body", "", http.StatusBadRequest, 0},
		{"wrong types", `{"input":"lots"}`, http.StatusBadRequest, 0},
		{"unknown model", `{"modelID":"nope/nope","input":10,"output":5}`, http.StatusOK, table.CalcCost("nope/nope", 10, 5, 0, 0)},
		{"zero usage", `{"modelID":"","input":0,"output":0}`, http.StatusOK, 0},
		{"with cache tokens", `{"modelID":"anthropic/claude-sonnet-4-20250514","input":100,"output":50,"cacheRead":10,"cacheWrite":20}`, http.StatusOK,
			table.CalcCost("anthropic/claude-sonnet-4-20250514", 100, 50, 10, 20)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := moduletest.Do(mux, http.MethodPost, "/api/cost/calc", tt.body, "")
			if rec.Code != tt.wantCode {
				t.Fatalf("got %d, want %d: %s", rec.Code, tt.wantCode, rec.Body.String())
			}
			if tt.wantCode != http.StatusOK {
				return
			}
			var payload struct {
				Cost  float64 `json:"cost"`
				Known bool    `json:"known"`
			}
			decode(t, rec, &payload)
			if payload.Cost != tt.want {
				t.Errorf("cost = %v, want the pricing table's %v", payload.Cost, tt.want)
			}
			if strings.Contains(tt.name, "unknown") && payload.Known {
				t.Error("known = true for an unknown model")
			}
		})
	}
	if rec := moduletest.Do(mux, http.MethodGet, "/api/cost/calc", "", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET = %d, want 405", rec.Code)
	}
}

// Every read route goes through the auth guard; subscription usage through
// the localhost guard instead.
func TestRoutesUseServerGuards(t *testing.T) {
	var auth, local atomic.Int32
	deny := func(n *atomic.Int32) func(http.HandlerFunc) http.HandlerFunc {
		return func(http.HandlerFunc) http.HandlerFunc {
			return func(w http.ResponseWriter, _ *http.Request) {
				n.Add(1)
				http.Error(w, "denied", http.StatusUnauthorized)
			}
		}
	}
	mux := routesWith(NewModule(Deps{}), module.Guards{Auth: deny(&auth), Localhost: deny(&local)})
	for _, path := range []string{"/api/stats", "/api/analytics/overview", "/api/metrics", "/api/permission-stats", "/api/analytics/ui-usage"} {
		if rec := moduletest.Do(mux, http.MethodGet, path, "", ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s = %d, want the auth guard's 401", path, rec.Code)
		}
	}
	for _, path := range []string{"/api/ui-usage", "/api/cost/calc"} {
		if rec := moduletest.Do(mux, http.MethodPost, path, "{}", ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("POST %s = %d, want the auth guard's 401", path, rec.Code)
		}
	}
	if rec := moduletest.Do(mux, http.MethodGet, "/api/provider-usage", "", ""); rec.Code != http.StatusUnauthorized || local.Load() != 1 {
		t.Fatalf("provider usage = %d (localhost guard calls %d)", rec.Code, local.Load())
	}
	// A wrong method answers 405 before any guard runs.
	before := auth.Load()
	if rec := moduletest.Do(mux, http.MethodPost, "/api/stats", "", ""); rec.Code != http.StatusMethodNotAllowed || auth.Load() != before {
		t.Fatalf("POST /api/stats = %d, auth guard calls %d → %d", rec.Code, before, auth.Load())
	}
}

// Run samples database sizes at once, keeps working until cancelled, and
// returns only after its workers have, so nothing queries a closed database.
func TestRunSamplesAndStopsOnCancel(t *testing.T) {
	f := newFixture(t)
	f.getStats = func(context.Context) (*db.Stats, error) { return &db.Stats{}, nil }
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.Run(ctx) }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		samples, err := f.deps.Store.DatabaseSizeSamples(t.Context(), 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(samples) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("samples = %+v, want an opencode and an ocman sample", samples)
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-done:
		t.Fatal("Run returned before cancellation")
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}
}

func TestDashboardIgnoresLogOrdering(t *testing.T) {
	opts := metricsOptions(httptest.NewRequest(http.MethodGet, "/api/metrics?search=repo&order=duration", nil))
	if opts.Search != "" || opts.Slowest {
		t.Fatal("dashboard accepts search and sort")
	}
}
