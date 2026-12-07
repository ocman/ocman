package db

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/state"
)

func TestAgentRunHoursMissedWaitResolutionAcrossRestart(t *testing.T) {
	d := openTestDB(t)
	defer d.Close()
	hour := time.Hour.Milliseconds()
	insertSession(t, d, "s", "session", "/repo", hour, 4*hour)
	path := filepath.Join(t.TempDir(), "state.db")
	store, err := state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.StartAgentUserWait(t.Context(), "opencode", "s", "permission", "p", hour+hour/4); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	// Ocman is offline while the user answers and two assistant intervals finish.
	for _, row := range []struct {
		id         string
		start, end int64
	}{
		{"owning", hour, 2 * hour}, {"later", 2*hour + hour/6, 3 * hour},
	} {
		insertMessage(t, d, row.id, "s", row.start, map[string]any{"role": "assistant", "time": map[string]any{"created": row.start, "completed": row.end}})
	}
	store, err = state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	check := func(since int64, want []AgentRunHour) {
		t.Helper()
		observed, err := store.AgentUserWaits(t.Context(), "opencode", since, 4*hour)
		if err != nil {
			t.Fatal(err)
		}
		waits := map[string][]RunInterval{}
		for _, wait := range observed {
			waits[wait.SessionID] = append(waits[wait.SessionID], RunInterval{wait.Start, wait.End})
		}
		got, err := storedFixture(t, d).GetAgentRunHours(t.Context(), since, 4*hour, "/repo", waits)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("runtime after restart = %v, %v; want %v", got, err, want)
		}
	}
	check(hour, []AgentRunHour{{hour, 15}, {2 * hour, 50}, {3 * hour, 0}})
	check(2*hour, []AgentRunHour{{2 * hour, 50}, {3 * hour, 0}})
	// A later observed idle must not cement a subtraction from the later turn.
	if err := store.ResolveSessionUserWaits(t.Context(), "opencode", "s", 3*hour); err != nil {
		t.Fatal(err)
	}
	check(hour, []AgentRunHour{{hour, 15}, {2 * hour, 50}, {3 * hour, 0}})
}

func TestAgentRunBucketsCrossHoursAndEmpty(t *testing.T) {
	hour := time.Hour.Milliseconds()
	runs := map[string][]RunInterval{"a": {{hour + hour/2, 2*hour + hour/2}, {3 * hour, 3 * hour}}}
	waits := map[string][]RunInterval{"a": {{0, hour}, {2 * hour, 2*hour + hour/4}, {2*hour + hour/8, 2*hour + hour/4}}}
	got := agentRunBuckets(runs, waits, 0, 3*hour)
	want := []AgentRunHour{{hour, 30}, {2 * hour, 15}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := agentRunBuckets(nil, nil, 0, 3*hour); got == nil || len(got) != 0 {
		t.Fatal(got)
	}
	if got := agentRunBuckets(nil, nil, hour, 3*hour); !reflect.DeepEqual(got, []AgentRunHour{{hour, 0}, {2 * hour, 0}}) {
		t.Fatal(got)
	}
}
