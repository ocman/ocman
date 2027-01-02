package sessionlifecycle

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state/statetest"
)

func captureLogs(t *testing.T) *logtest.Hook {
	t.Helper()
	logger := log.StandardLogger()
	old := logger.ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { logger.ReplaceHooks(old) })
	return logtest.NewGlobal()
}

// setupTimings returns the phases of the one setup summary in the log.
func setupTimings(t *testing.T, hook *logtest.Hook, failed bool) string {
	t.Helper()
	var line *log.Entry
	for _, entry := range hook.AllEntries() {
		if entry.Message != "session setup finished" {
			continue
		}
		if line != nil {
			t.Fatal("setup logged its timing twice")
		}
		line = entry
	}
	if line == nil {
		t.Fatal("setup left no timing line")
	}
	if line.Level != log.InfoLevel || line.Data["session_id"] != draftID || line.Data["failed"] != failed {
		t.Errorf("unexpected line: %s %v", line.Level, line.Data)
	}
	if _, ok := line.Data["duration_ms"].(int64); !ok {
		t.Errorf("no duration in %v", line.Data)
	}
	if text, _ := line.String(); strings.Contains(text, "private words") {
		t.Error("the prompt leaked into the log")
	}
	timings, _ := line.Data["timings"].(string)
	return timings
}

// Setup runs in the background, where no request log reports a slow start.
func TestDraftSetupLogsWhereTheTimeWent(t *testing.T) {
	for _, tc := range []struct {
		name, worktree string
		sendErr        error
		failed         bool
		phases         []string
	}{
		{"success", "false", nil, false, []string{"launch_wait", "runtime_ready", "first_prompt"}},
		{"first message failure", "false", errors.New("rejected"), true, []string{"launch_wait", "runtime_ready", "first_prompt"}},
		// startHost refuses this prompt, like a remote owner that cannot create
		// the worktree. Its own phases never reach the hub.
		{"remote worktree failure", "true", nil, true, []string{"launch_wait", "worktree_session"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hook := captureLogs(t)
			var steps []string
			svc := &startSessions{create: func(req platforms.CreateSessionRequest, _ []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
				return &platforms.CreateSessionResponse{ID: req.Creation.SessionID}, nil
			}}
			m := NewModule(Deps{DB: statetest.Open(t, Schema).SQL(), Sessions: func() Sessions { return svc },
				Owner: func(http.ResponseWriter, string, string) (hostsvc.Host, bool) { return &startHost{steps: &steps}, true },
				CreatePlatform: func(_ context.Context, _ hostsvc.Host, id, model string) (string, string, error) {
					return id, model, nil
				},
				PermissionDefaults: func(context.Context, string, string) ([]platforms.PermissionRule, error) { return nil, nil },
				Broadcast:          func(string, []byte) {},
				SendNow:            func(context.Context, string, platforms.SendMessageRequest) error { return tc.sendErr },
			})
			if err := m.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			w := draftCall(m, "POST", "/api/session-drafts/"+draftID+"/start", `{"directory":"/repo","remoteId":"box","platform":"r-box:claudecode","worktree":`+tc.worktree+`,"prompt":"private words","send":{"message":"private words"}}`)
			if w.Code != http.StatusAccepted {
				t.Fatal(w.Code, w.Body.String())
			}
			m.Finalize()
			timings := setupTimings(t, hook, tc.failed)
			for _, phase := range tc.phases {
				if !strings.Contains(timings, phase+";dur=") {
					t.Errorf("timings %q miss %s", timings, phase)
				}
			}
		})
	}
}

// A setup that ends before it creates anything is still accounted for.
func TestInterruptedDraftSetupLogsTiming(t *testing.T) {
	for _, name := range []string{"canceled while queued", "starting state not saved"} {
		t.Run(name, func(t *testing.T) {
			hook := captureLogs(t)
			db := statetest.Open(t, Schema)
			m := NewModule(Deps{DB: db.SQL()})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if name == "canceled while queued" {
				for range cap(m.launchSlots) {
					m.launchSlots <- struct{}{}
				}
				cancel()
			} else if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			m.launchDraft(ctx, draftID, []byte(`{"prompt":"private words"}`))
			if timings := setupTimings(t, hook, true); !strings.Contains(timings, "launch_wait;dur=") {
				t.Errorf("timings %q miss the wait for a launch slot", timings)
			}
		})
	}
}
