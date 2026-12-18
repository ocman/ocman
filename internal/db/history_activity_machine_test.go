package db

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/statev2"
)

func TestDailyActivityMachineFilter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	store, err := statev2.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	at := time.Now().UnixMilli()
	for _, owner := range []string{"one", "two"} {
		id := "source-" + owner
		if err := store.RegisterInstance(t.Context(), statev2.Instance{ID: id, OwnerID: owner, Platform: "agent", SourceKey: "source"}); err != nil {
			t.Fatal(err)
		}
		_, err = store.Commit(t.Context(), statev2.Batch{
			Session: statev2.Session{Key: statev2.Key{InstanceID: id, SessionID: "session"}, Directory: "/repo", CreatedAt: at, UpdatedAt: at},
			Messages: []statev2.Message{
				{ID: "prompt", Role: "user", CreatedAt: at, Extensions: json.RawMessage(`{"role":"user"}`)},
				{ID: "reply", Role: "assistant", CreatedAt: at, CompletedAt: at, Extensions: json.RawMessage(`{"role":"assistant","tokens":{"input":5,"output":2}}`)},
			},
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

	// A cutoff inside the hour also exercises the exact boundary-fact path.
	for _, cutoff := range []int64{0, at} {
		for _, tc := range []struct {
			machine, dir string
			want         int
		}{{"", "", 2}, {"one", "", 1}, {"two", "/repo", 1}, {"missing", "", 0}, {"one", "/elsewhere", 0}} {
			days, err := reader.GetDailyActivity(t.Context(), cutoff, "", tc.dir, tc.machine)
			if err != nil {
				t.Fatal(err)
			}
			var sessions, replies, prompts int
			for _, day := range days {
				sessions += day.Sessions
				replies += day.Messages
				prompts += day.UserMessages
			}
			if sessions != tc.want || replies != tc.want || prompts != tc.want {
				t.Errorf("cutoff=%d machine=%q dir=%q: sessions=%d replies=%d prompts=%d, want %d each",
					cutoff, tc.machine, tc.dir, sessions, replies, prompts, tc.want)
			}
		}
	}
}

// commitStart stores one main session started at `at` with one prompt.
func commitStart(t *testing.T, store *statev2.DB, id string, at int64) {
	t.Helper()
	_, err := store.Commit(t.Context(), statev2.Batch{
		Session:  statev2.Session{Key: statev2.Key{InstanceID: "source", SessionID: id}, CreatedAt: at, UpdatedAt: at},
		Messages: []statev2.Message{{ID: id + "-prompt", Role: "user", CreatedAt: at, Extensions: json.RawMessage(`{"role":"user"}`)}},
	})
	if err != nil {
		t.Fatal(err)
	}
}

func dailyTotals(days []DailyActivity) (sessions, prompts int) {
	for _, day := range days {
		sessions += day.Sessions
		prompts += day.UserMessages
	}
	return sessions, prompts
}

// An explicit `since` is an exact elapsed window: activity earlier on the
// window's first calendar day stays excluded. Without one, the rolling year
// starts inside the first returned day, so every later day is whole.
func TestDailyActivityCutoffs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	store, err := statev2.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.RegisterInstance(t.Context(), statev2.Instance{ID: "source", OwnerID: "owner", Platform: "agent", SourceKey: "source"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	second := now.AddDate(0, 0, -364)
	secondMidnight := time.Date(second.Year(), second.Month(), second.Day(), 0, 0, 0, 0, time.Local)
	commitStart(t, store, "stale", now.Add(-25*time.Hour).UnixMilli())
	commitStart(t, store, "recent", now.Add(-time.Hour).UnixMilli())
	commitStart(t, store, "early", secondMidnight.Add(time.Minute).UnixMilli())
	reader, err := OpenHistoryAnalytics(path, []string{"source"})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	days, err := reader.GetDailyActivity(t.Context(), now.Add(-24*time.Hour).UnixMilli(), "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if sessions, prompts := dailyTotals(days); sessions != 1 || prompts != 1 {
		t.Errorf("last 24 hours = %d sessions, %d prompts; want only the recent start", sessions, prompts)
	}

	days, err = reader.GetDailyActivity(t.Context(), 0, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if days[1].Date != secondMidnight.Format(time.DateOnly) || days[1].Sessions != 1 || days[1].UserMessages != 1 {
		t.Errorf("second returned day = %+v; want the start just after its midnight", days[1])
	}
	if sessions, _ := dailyTotals(days); sessions != 3 {
		t.Errorf("rolling year = %d sessions, want 3", sessions)
	}
}
