package state

import (
	"math"
	"reflect"
	"testing"

	_ "modernc.org/sqlite"
)

func TestPermissionApprovalStatsLifecycleUpdatesAndFilters(t *testing.T) {
	db := openTestStateDB(t)
	ctx := t.Context()
	day1 := int64(1_700_006_400_000) // 2023-11-15T00:00:00Z
	day2 := day1 + 86_400_000

	updates := []PermissionLifecycle{
		{Platform: "opencode", SessionID: "s1", PermissionID: "p1", Directory: "/repo", RequestedAt: day1 + 100},
		{Platform: "opencode", SessionID: "s1", PermissionID: "p1", JudgeStartedAt: day1 + 200, EvaluationMethod: "judge"},
		{Platform: "opencode", SessionID: "s1", PermissionID: "p1", JudgeCompletedAt: day1 + 500, ResolvedAt: day1 + 600, EvaluationResult: "safe", Resolution: "auto-approved"},
		// Empty and stale duplicate facts cannot erase or replace the completed lifecycle.
		{Platform: "opencode", SessionID: "s1", PermissionID: "p1", Directory: "/wrong", RequestedAt: day2, Resolution: "user-rejected"},
		{Platform: "opencode", SessionID: "s2", PermissionID: "p2", Directory: "/repo", RequestedAt: day1 + 1_000, EvaluationMethod: "judge"},
		{Platform: "opencode", SessionID: "s2", PermissionID: "p2", ResolvedAt: day1 + 1_700, Resolution: "user-once", ManuallyPreempted: true},
		{Platform: "opencode", SessionID: "s3", PermissionID: "p3", Directory: "/repo", RequestedAt: day2 + 100, EvaluationMethod: "cache", EvaluationResult: "cache-safe", ResolvedAt: day2 + 200, Resolution: "auto-approved"},
		{Platform: "opencode", SessionID: "s4", PermissionID: "p4", Directory: "/repo", RequestedAt: day2 + 300, EvaluationMethod: "denylist", EvaluationResult: "denylisted", ResolvedAt: day2 + 400, Resolution: "cancelled"},
		{Platform: "opencode", SessionID: "s5", PermissionID: "p5", Directory: "/repo", RequestedAt: day2 + 500, JudgeStartedAt: day2 + 600, JudgeCompletedAt: day2 + 1_100, ResolvedAt: day2 + 1_600, EvaluationMethod: "judge", EvaluationResult: "unsafe", Resolution: "user-rejected"},
		{Platform: "opencode", SessionID: "s5", PermissionID: "p8", Directory: "/repo", RequestedAt: day2 + 800, ResolvedAt: day2 + 2_800, Resolution: "user-always"},
		{Platform: "opencode", SessionID: "s6", PermissionID: "p9", Directory: "/repo", RequestedAt: day2 + 900},
		{Platform: "opencode", SessionID: "other", PermissionID: "p6", Directory: "/other", RequestedAt: day2, EvaluationMethod: "judge", EvaluationResult: "error"},
		{Platform: "opencode", SessionID: "worktree", PermissionID: "p7", Directory: "/src/.worktrees/repo/task", RequestedAt: day2 + 700, EvaluationMethod: "judge", EvaluationResult: "safe", Resolution: "auto-approved"},
	}
	for _, update := range updates {
		if err := db.UpsertPermissionLifecycle(ctx, update); err != nil {
			t.Fatalf("UpsertPermissionLifecycle(%+v): %v", update, err)
		}
	}

	stats, err := db.PermissionApprovalStats(ctx, day1, "/repo")
	if err != nil {
		t.Fatal(err)
	}
	bounded, err := db.PermissionApprovalWindow(ctx, day1, day2, "/repo")
	if err != nil || bounded.EligibleRequests != 2 || stats.UserDenied != 1 || stats.RepeatRequests != 1 {
		t.Fatalf("bounded=%+v all=%+v err=%v", bounded, stats, err)
	}
	if stats.EligibleRequests != 7 || stats.AutoApprovedCount != 2 || stats.JudgmentRequests != 3 || stats.ManualPreemptions != 1 {
		t.Fatalf("counts = %+v", stats)
	}
	if stats.UserDecisionCount != 3 || stats.AffectedSessions != 2 || stats.UnresolvedEligibleRequests != 1 {
		t.Fatalf("interruption counts = %+v", stats)
	}
	if math.Abs(stats.AutoApprovedRate-2.0/7.0) > 1e-9 || math.Abs(stats.ManualPreemptionRate-1.0/3.0) > 1e-9 || math.Abs(stats.UserDecisionRate-3.0/7.0) > 1e-9 {
		t.Fatalf("rates = auto %v, preemption %v", stats.AutoApprovedRate, stats.ManualPreemptionRate)
	}
	if stats.MedianJudgmentDurationMs != 400 || stats.MedianManualResponseDurationMs != 700 {
		t.Fatalf("medians = judgment %d, manual %d", stats.MedianJudgmentDurationMs, stats.MedianManualResponseDurationMs)
	}
	if stats.ObservedUserWaitMs != 3_800 || stats.P50UserWaitMs != 1_100 || stats.P95UserWaitMs != 2_000 {
		t.Fatalf("user wait = total %d, p50 %d, p95 %d", stats.ObservedUserWaitMs, stats.P50UserWaitMs, stats.P95UserWaitMs)
	}
	wantDaily := []PermissionApprovalDaily{
		{Date: "2023-11-15", EvaluationResults: map[string]int{"safe": 1}, ManualPreemptions: 1, Requests: 2, UserDecisions: 1, ObservedUserWaitMs: 700},
		{Date: "2023-11-16", EvaluationResults: map[string]int{"cache-safe": 1, "denylisted": 1, "unsafe": 1}, ManualPreemptions: 0, Requests: 5, UserDecisions: 2, ObservedUserWaitMs: 3_100},
	}
	if !reflect.DeepEqual(stats.Daily, wantDaily) {
		t.Fatalf("daily = %#v, want %#v", stats.Daily, wantDaily)
	}

	day2Stats, err := db.PermissionApprovalStats(ctx, day2, "/repo")
	if err != nil {
		t.Fatal(err)
	}
	if day2Stats.EligibleRequests != 5 || len(day2Stats.Daily) != 1 || day2Stats.Daily[0].Date != "2023-11-16" {
		t.Fatalf("day-two filter = %+v", day2Stats)
	}

	allStats, err := db.PermissionApprovalStats(ctx, day1, "")
	if err != nil {
		t.Fatal(err)
	}
	if allStats.EligibleRequests != 9 {
		t.Fatalf("all-project eligible requests = %d, want 9", allStats.EligibleRequests)
	}

	projectStats, err := db.PermissionApprovalStats(ctx, day1, "/src/repo")
	if err != nil {
		t.Fatal(err)
	}
	if projectStats.EligibleRequests != 1 || projectStats.AutoApprovedCount != 1 {
		t.Fatalf("folded worktree project stats = %+v", projectStats)
	}
}

func TestResolutionDoesNotSeedRepeat(t *testing.T) {
	d := openTestStateDB(t)
	for _, row := range []PermissionLifecycle{{Platform: "p", SessionID: "session", PermissionID: "a", Resolution: "user-once", ResolvedAt: 10}, {Platform: "p", SessionID: "session", PermissionID: "b", RequestedAt: 20}} {
		if err := d.UpsertPermissionLifecycle(t.Context(), row); err != nil {
			t.Fatal(err)
		}
	}
	stats, err := d.PermissionApprovalStats(t.Context(), 0, "")
	if err != nil || stats.RepeatRequests != 0 || stats.EligibleRequests != 1 {
		t.Fatalf("stats=%+v err=%v", stats, err)
	}
}
