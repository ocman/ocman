package codexprovider

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/codex/acptest"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func writeGoal(t *testing.T, path, status string) {
	t.Helper()
	data, err := json.Marshal(acptest.State{Goal: &codexappserver.ThreadGoal{Objective: "ship the release", Status: status}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func listNativeWork(t *testing.T, h *harness) []platforms.NativeWork {
	t.Helper()
	var work []platforms.NativeWork
	if code := h.call("GET", "/sessions/thr/native-work", nil, &work); code != http.StatusOK {
		t.Fatalf("native work = %d", code)
	}
	return work
}

// An active goal keeps starting turns on its own. A switch lists it and
// pauses it through codex-acp, keeping the objective.
func TestNativeWorkPausesAnActiveGoal(t *testing.T) {
	h, path := acpHarness(t)
	writeGoal(t, path, "active")
	createACP(t, h)
	var hello providerprotocol.Hello
	if h.call("GET", "/hello", nil, &hello); !hello.Capabilities.NativeWork {
		t.Fatal("supervisor does not advertise native work")
	}
	work := listNativeWork(t, h)
	if len(work) != 1 || work[0].ID != goalWorkID || work[0].Kind != "loop" || work[0].Description != "Codex goal (/goal): ship the release" {
		t.Fatalf("work = %+v", work)
	}
	// Other IDs name work that already ended.
	if code := h.call("POST", "/sessions/thr/native-work", providerprotocol.StopNativeWorkRequest{IDs: []string{"other"}}, nil); code != http.StatusNoContent {
		t.Fatal(code)
	}
	if slices.Contains(acptest.ReadState(path).Calls, goalControlMethod) {
		t.Fatal("unrelated stop paused the goal")
	}
	if code := h.call("POST", "/sessions/thr/native-work", providerprotocol.StopNativeWorkRequest{IDs: []string{goalWorkID}}, nil); code != http.StatusNoContent {
		t.Fatal(code)
	}
	state := acptest.ReadState(path)
	if state.Goal == nil || state.Goal.Status != "paused" || state.Goal.Objective != "ship the release" || !slices.Contains(state.Calls, goalControlMethod) {
		t.Fatalf("goal after stop = %+v calls %v", state.Goal, state.Calls)
	}
	if work := listNativeWork(t, h); len(work) != 0 {
		t.Fatalf("work after stop = %+v", work)
	}
	// A goal that no longer runs is not stopped again.
	if code := h.call("POST", "/sessions/thr/native-work", providerprotocol.StopNativeWorkRequest{IDs: []string{goalWorkID}}, nil); code != http.StatusNoContent {
		t.Fatal(code)
	}
	for _, call := range h.fake().Calls() {
		if slices.Contains([]string{"thread/resume", "thread/goal/set", "turn/start"}, call.Method) {
			t.Fatalf("native reader became an execution owner: %s", call.Method)
		}
	}
}

func TestNativeWorkGoalStates(t *testing.T) {
	for _, tc := range []struct {
		status string
		want   int
	}{
		{"active", 1}, {"usageLimited", 1}, {"paused", 0}, {"blocked", 0}, {"complete", 0}, {"budgetLimited", 0}, {"", 0},
	} {
		t.Run(tc.status, func(t *testing.T) {
			h, path := acpHarness(t)
			if tc.status != "" {
				writeGoal(t, path, tc.status)
			}
			createACP(t, h)
			if work := listNativeWork(t, h); len(work) != tc.want {
				t.Fatalf("work = %+v", work)
			}
		})
	}
}

func TestNativeWorkGoalReadFailures(t *testing.T) {
	t.Run("goals disabled", func(t *testing.T) {
		t.Setenv("FAKE_CODEX_GOAL_ERROR", "goals feature is disabled")
		h, path := acpHarness(t)
		writeGoal(t, path, "active")
		createACP(t, h)
		if work := listNativeWork(t, h); len(work) != 0 {
			t.Fatalf("work = %+v", work)
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		t.Setenv("FAKE_CODEX_GOAL_ERROR", "failed to read thread goal: database is locked")
		h, path := acpHarness(t)
		writeGoal(t, path, "active")
		createACP(t, h)
		if code := h.call("GET", "/sessions/thr/native-work", nil, nil); code < 400 {
			t.Fatalf("unreadable goal = %d", code)
		}
		if code := h.call("POST", "/sessions/thr/native-work", providerprotocol.StopNativeWorkRequest{IDs: []string{goalWorkID}}, nil); code < 400 {
			t.Fatalf("stop with unreadable goal = %d", code)
		}
	})
	t.Run("pause not applied", func(t *testing.T) {
		t.Setenv("FAKE_CODEX_ACP_GOAL_IGNORED", "1")
		h, path := acpHarness(t)
		writeGoal(t, path, "active")
		createACP(t, h)
		if code := h.call("POST", "/sessions/thr/native-work", providerprotocol.StopNativeWorkRequest{IDs: []string{goalWorkID}}, nil); code < 400 {
			t.Fatalf("stop that left the goal active = %d", code)
		}
	})
	if !goalsUnavailable(&codexappserver.RPCError{Code: -32601, Message: "method not found"}) || goalsUnavailable(os.ErrNotExist) {
		t.Fatal("goal availability misclassified")
	}
}
