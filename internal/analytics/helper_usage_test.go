package analytics

import (
	"context"
	"reflect"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/statev2"
)

func TestHelperUsageAddsCostButNoSession(t *testing.T) {
	_, h, now := analyticsParityFixture(t)
	read := func() (*db.Stats, int, []db.SessionLogEntry, db.SessionConcurrency, []db.DailyActivity, [2]int) {
		t.Helper()
		reader, release, reason := h.projection(t.Context())
		if reader == nil {
			t.Fatal(reason)
		}
		defer release()
		stats, err := reader.GetStats(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		hours, err := reader.HourlyWindow(t.Context(), 0, 0, "")
		if err != nil {
			t.Fatal(err)
		}
		sessions := 0
		for _, hour := range hours {
			sessions += hour.Sessions
		}
		log, err := reader.GetMetricsLog(t.Context(), db.MetricsDashboardOptions{SessionLimit: 100, SessionIdentity: func(ctx context.Context, instance, id string) (string, error) {
			if instance == h.Helpers {
				return h.Store.HelperUsageSession(ctx, "owner", id)
			}
			return id, nil
		}}, db.MetricsLogSessions)
		if err != nil {
			t.Fatal(err)
		}
		// The helper ends exactly now, so look past it.
		busy, err := reader.GetSessionConcurrency(t.Context(), now.Add(-24*time.Hour).UnixMilli(), now.Add(time.Hour).UnixMilli(), "")
		if err != nil {
			t.Fatal(err)
		}
		days, err := reader.GetDailyActivity(t.Context(), 0, "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		dashboard, err := reader.GetMetricsDashboard(t.Context(), db.MetricsDashboardOptions{Days: 30})
		if err != nil {
			t.Fatal(err)
		}
		return stats, sessions, log.Sessions, busy, days, [2]int{dashboard.Summary.SuccessfulRequests, dashboard.Summary.ErrorRequests}
	}
	before, sessions, log, busy, days, outcomes := read()
	h.Helpers = statev2.HelperInstanceID("owner")
	if err := h.Store.RecordHelperUsage(t.Context(), "owner", statev2.HelperUsage{ID: "ocm_11111111-1111-4111-8111-111111111111", SessionID: "root",
		Directory: "/repo", StartedAt: now.UnixMilli() - 10, CompletedAt: now.UnixMilli(), Models: []statev2.HelperModelUsage{{Provider: "p", Model: "org/model", Cost: 2, Input: 40}}}); err != nil {
		t.Fatal(err)
	}
	after, sessionsAfter, logAfter, busyAfter, daysAfter, outcomesAfter := read()
	if after.TotalSessions != before.TotalSessions || after.SubagentSessions != before.SubagentSessions || sessionsAfter != sessions || len(log) == 0 || len(logAfter) != len(log) {
		t.Fatalf("a helper counted as a session: %+v then %+v", before, after)
	}
	if outcomes == [2]int{} || outcomesAfter != outcomes {
		t.Fatalf("a helper counted as a request outcome: %v then %v", outcomes, outcomesAfter)
	}
	if !reflect.DeepEqual(busyAfter, busy) || !reflect.DeepEqual(daysAfter, days) {
		t.Fatalf("a helper counted as agent activity: %+v then %+v", busy, busyAfter)
	}
	if after.TotalCost != before.TotalCost+2 || after.TotalTokensIn != before.TotalTokensIn+40 {
		t.Fatalf("helper usage is missing: %+v then %+v", before, after)
	}
}

func recordHelper(t *testing.T, h *HistoryAnalytics, id, session string, start, end int64) {
	t.Helper()
	if err := h.Store.RecordHelperUsage(t.Context(), "owner", statev2.HelperUsage{ID: "ocm_" + id + "1111111-1111-4111-8111-111111111111", SessionID: session, Directory: "/repo",
		StartedAt: start, CompletedAt: end, Models: []statev2.HelperModelUsage{{Provider: "p", Model: "org/model", Cost: 2, Input: 40}, {Provider: "p", Model: "side", Cost: 1, Output: 7}}}); err != nil {
		t.Fatal(err)
	}
}

// Side questions cost money, but they are not requests: only spend and tokens change.
func TestHelperUsageStaysOutOfRequestMetrics(t *testing.T) {
	_, h, now := analyticsParityFixture(t)
	h.Helpers = statev2.HelperInstanceID("owner")
	read := func(opts db.MetricsDashboardOptions) (*db.MetricsDashboard, *db.MetricsPerformance, []db.ModelUsage) {
		t.Helper()
		reader, release, reason := h.projection(t.Context())
		if reader == nil {
			t.Fatal(reason)
		}
		defer release()
		opts.RequestLimit, opts.SessionLimit, opts.ProjectLimit, opts.Group = 1000, 1000, 1000, "model"
		opts.SessionIdentity = func(ctx context.Context, instance, id string) (string, error) {
			if instance == h.Helpers {
				return h.Store.HelperUsageSession(ctx, "owner", id)
			}
			return id, nil
		}
		dashboard, err := reader.GetMetricsDashboard(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		performance, err := reader.GetMetricsPerformance(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		models, err := reader.GetModelUsage(t.Context(), opts.Since, "")
		if err != nil {
			t.Fatal(err)
		}
		return dashboard, performance, models
	}
	counts := func(models []db.ModelUsage) (n int) {
		for _, m := range models {
			n += m.Count
		}
		return n
	}
	since := now.Add(-20 * 24 * time.Hour).UnixMilli()
	mixed := db.MetricsDashboardOptions{Days: 30, Since: since}
	before, perfBefore, modelsBefore := read(mixed)
	if before.Summary.Requests == 0 || len(before.Sessions) == 0 {
		t.Fatalf("fixture has no requests: %+v", before.Summary)
	}
	session := before.Sessions[0]
	recordHelper(t, h, "1", session.ID, now.UnixMilli()-90_000, now.UnixMilli())
	recordHelper(t, h, "2", "ocm_not-in-this-window", now.UnixMilli()-80_000, now.UnixMilli())
	after, perfAfter, modelsAfter := read(mixed)

	same := func(name string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %+v, want %+v", name, got, want)
		}
	}
	spent := after.Summary.TotalCost - before.Summary.TotalCost
	if spent != 6 || after.Summary.TotalTokens != before.Summary.TotalTokens+94 {
		t.Errorf("spend grew by %v, tokens from %d to %d", spent, before.Summary.TotalTokens, after.Summary.TotalTokens)
	}
	a, b := after.Summary, before.Summary
	same("requests", []any{a.Requests, a.CompletedRequests, a.ErrorRequests, a.SuccessfulRequests, a.ErrorRate}, []any{b.Requests, b.CompletedRequests, b.ErrorRequests, b.SuccessfulRequests, b.ErrorRate})
	same("latency", []any{a.AvgDurationMs, a.P50DurationMs, a.P95DurationMs, a.TotalDurationMs, a.AvgTokensPerSec}, []any{b.AvgDurationMs, b.P50DurationMs, b.P95DurationMs, b.TotalDurationMs, b.AvgTokensPerSec})
	same("cost per success", a.CostPerSuccessfulRequest, b.CostPerSuccessfulRequest)
	same("stop reasons", after.StopReasons, before.StopReasons)
	same("agents", after.Agents, before.Agents)
	same("request log", after.Requests, before.Requests)
	same("request total", after.TotalRequests, before.TotalRequests)
	same("sessions", after.TotalSessions, before.TotalSessions)
	same("model requests", counts(modelsAfter), counts(modelsBefore))
	for _, got := range after.Sessions {
		if got.ID == session.ID && (got.Requests != session.Requests || got.Cost != session.Cost+3 || got.Title != session.Title || got.LastRequestTime != session.LastRequestTime) {
			t.Errorf("session = %+v, want the cost added to %+v", got, session)
		}
	}
	total := func(points []db.SpendPoint) (requests int) {
		for _, p := range points {
			requests += p.Requests
		}
		return requests
	}
	same("breakdown requests", total(perfAfter.Breakdown), total(perfBefore.Breakdown))
	costs := func(points []db.SpendPoint) (all, requests float64) {
		for _, p := range points {
			all, requests = all+p.Effective, requests+p.RequestEffective
		}
		return all, requests
	}
	allBefore, requestsBefore := costs(perfBefore.Breakdown)
	allAfter, requestsAfter := costs(perfAfter.Breakdown)
	if allBefore == 0 || requestsBefore != allBefore || requestsAfter != requestsBefore || allAfter <= allBefore {
		t.Errorf("breakdown cost from %v to %v, of requests from %v to %v", allBefore, allAfter, requestsBefore, requestsAfter)
	}

	// A window with side questions only has spend, but no requests or sessions.
	only, _, _ := read(db.MetricsDashboardOptions{Days: 1, Since: now.UnixMilli() - 95_000, ModelFilter: "p/side"})
	if only.Summary.Requests != 0 || only.Summary.TotalCost != 2 || only.TotalSessions != 0 || only.TotalProjects != 0 || len(only.Requests) != 0 || len(only.StopReasons) != 0 || only.Summary.P95DurationMs != 0 {
		t.Errorf("helper-only window = %+v, %d sessions, %+v", only.Summary, only.TotalSessions, only.StopReasons)
	}
}

// Helpers overlap, so one that started first can be stored last. Telemetry must
// still count it, once.
func TestTelemetryCountsHelpersStoredOutOfOrder(t *testing.T) {
	f, h, now := analyticsParityFixture(t)
	h.Helpers = statev2.HelperInstanceID("owner")
	recordHelper(t, h, "1", "root", now.UnixMilli()-5_000, now.UnixMilli())
	reader := sdkmetric.NewManualReader()
	metrics, err := newLLMMetrics(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	cursor, seeded := db.LLMMessageCursor{}, false
	tick := func() (requests, input int64) {
		t.Helper()
		f.runStoredLLMMetricsTick(t.Context(), metrics, &cursor, &seeded)
		var out metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &out); err != nil {
			t.Fatal(err)
		}
		for _, scope := range out.ScopeMetrics {
			for _, m := range scope.Metrics {
				sum, ok := m.Data.(metricdata.Sum[int64])
				if !ok {
					continue
				}
				for _, p := range sum.DataPoints {
					switch m.Name {
					case "ocman.llm.requests":
						requests += p.Value
					case "ocman.llm.tokens.input":
						input += p.Value
						if id, _ := p.Attributes.Value("session_id"); id.AsString() != "root" {
							t.Errorf("counted for %q", id.AsString())
						}
					}
				}
			}
		}
		return requests, input
	}
	tick() // what was stored before is not counted again
	recordHelper(t, h, "3", "root", now.UnixMilli()-1_000, now.UnixMilli())
	if requests, input := tick(); requests != 0 || input != 40 {
		t.Fatalf("after the later one: %d requests, %d tokens", requests, input)
	}
	recordHelper(t, h, "2", "root", now.UnixMilli()-4_000, now.UnixMilli())
	if requests, input := tick(); requests != 0 || input != 80 {
		t.Fatalf("after the earlier one: %d requests, %d tokens", requests, input)
	}
	if _, input := tick(); input != 80 {
		t.Fatalf("counted twice: %d tokens", input)
	}
}
