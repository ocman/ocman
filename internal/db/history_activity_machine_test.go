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

// An elapsed-days cutoff can land inside a later calendar day (daylight-saving
// offsets shift it by an hour). Daily counts must still cover whole days.
func TestDailyActivityCountsWholeDaysFromCutoff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	store, err := statev2.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.RegisterInstance(t.Context(), statev2.Instance{ID: "source", OwnerID: "owner", Platform: "agent", SourceKey: "source"}); err != nil {
		t.Fatal(err)
	}
	first := time.Now().AddDate(0, 0, -364)
	midnight := time.Date(first.Year(), first.Month(), first.Day(), 0, 0, 0, 0, time.Local)
	start := midnight.Add(10 * time.Minute).UnixMilli()
	_, err = store.Commit(t.Context(), statev2.Batch{
		Session: statev2.Session{Key: statev2.Key{InstanceID: "source", SessionID: "early"}, CreatedAt: start, UpdatedAt: start},
		Messages: []statev2.Message{
			{ID: "prompt", Role: "user", CreatedAt: start, Extensions: json.RawMessage(`{"role":"user"}`)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := OpenHistoryAnalytics(path, []string{"source"})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	days, err := reader.GetDailyActivity(t.Context(), midnight.Add(30*time.Minute).UnixMilli(), "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	label := midnight.Format(time.DateOnly)
	for _, day := range days {
		if day.Date == label {
			if day.Sessions != 1 || day.UserMessages != 1 {
				t.Fatalf("%s = %d sessions, %d prompts; want the start before the cutoff's time of day counted", label, day.Sessions, day.UserMessages)
			}
			return
		}
	}
	t.Fatalf("no bucket for %s", label)
}
