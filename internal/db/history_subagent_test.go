package db

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/statev2"
)

func TestMachineRetryDrilldown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	store, err := statev2.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, owner := range []string{"one", "two"} {
		id := "source-" + owner
		if err := store.RegisterInstance(t.Context(), statev2.Instance{ID: id, OwnerID: owner, Platform: "agent", SourceKey: "source"}); err != nil {
			t.Fatal(err)
		}
		_, err = store.Commit(t.Context(), statev2.Batch{
			Session:  statev2.Session{Key: statev2.Key{InstanceID: id, SessionID: "session"}, CreatedAt: 100, UpdatedAt: 200},
			Messages: []statev2.Message{{ID: "request", Role: "assistant", CreatedAt: 100, CompletedAt: 200, Extensions: json.RawMessage(`{"role":"assistant","cost":1,"tokens":{"input":5,"output":2}}`)}},
			Parts:    []statev2.Part{{ID: "event", MessageID: "request", Kind: "retry", Extensions: json.RawMessage(`{"type":"retry"}`)}},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	reader, err := OpenHistoryAnalytics(path, []string{"source-one", "source-two"})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for _, owner := range []string{"one", "two"} {
		opts := MetricsDashboardOptions{Group: "machine", Machine: owner, IncludeRetries: true}
		result, err := reader.GetMetricsPerformance(t.Context(), opts)
		if err != nil || len(result.Breakdown) != 1 || result.Breakdown[0].Name != owner || result.RetryEvents == nil || *result.RetryEvents != 1 {
			t.Fatalf("machine metrics=%+v error=%v", result, err)
		}
		logs, err := reader.GetMetricsLog(t.Context(), opts, MetricsLogRequests)
		if err != nil || logs.Total != 1 || len(logs.Requests) != 1 {
			t.Fatalf("logs=%+v error=%v", logs, err)
		}
	}
}

func TestHistoryHumanActivityExcludesClaudeSubagents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	store, err := statev2.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.RegisterInstance(t.Context(), statev2.Instance{ID: "claude", OwnerID: "owner", Platform: "claudecode", SourceKey: "/source"}); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UnixMilli()
	for _, child := range []bool{false, true} {
		id := "root"
		if child {
			id = "child"
		}
		_, err := store.Commit(t.Context(), statev2.Batch{Session: statev2.Session{Key: statev2.Key{InstanceID: "claude", SessionID: id}, Title: "Ordinary title", CreatedAt: at, UpdatedAt: at, Subagent: child}, Messages: []statev2.Message{{ID: id + "-user", Role: "user", CreatedAt: at, Extensions: json.RawMessage(`{"role":"user"}`)}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	reader, err := OpenHistoryAnalytics(path, []string{"claude"})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	classified, err := reader.HourlyOrigins(t.Context(), at, at+1, "", func(_ context.Context, keys [][3]string) (map[[3]string]string, error) {
		if len(keys) != 1 || keys[0][2] != "root" {
			t.Fatalf("unexpected classification candidates: %v", keys)
		}
		return map[[3]string]string{keys[0]: "routine"}, nil
	})
	if err != nil || classified[time.UnixMilli(at).Hour()].Routines != 1 {
		t.Fatalf("%v: %v", classified, err)
	}
	hours, err := reader.HourlyWindow(t.Context(), at, at+1, "")
	if err != nil || hours[time.UnixMilli(at).Hour()].Subagents != 1 {
		t.Fatalf("hours=%+v err=%v", hours, err)
	}
	for _, cutoff := range []int64{0, at} {
		days, err := reader.GetDailyActivity(t.Context(), cutoff, "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		var sessions, prompts int
		for _, day := range days {
			sessions += day.Sessions
			prompts += day.UserMessages
		}
		if sessions != 1 || prompts != 1 {
			t.Fatalf("human activity includes helper: sessions=%d prompts=%d cutoff=%d", sessions, prompts, cutoff)
		}
	}
}
