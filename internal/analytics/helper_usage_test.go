package analytics

import (
	"context"
	"reflect"
	"testing"
	"time"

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
