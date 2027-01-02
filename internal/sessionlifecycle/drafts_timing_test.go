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

// Setup runs in the background, where no request log reports a slow start.
func TestDraftSetupLogsWhereTheTimeWent(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[fail], func(t *testing.T) {
			hook := logtest.NewGlobal()
			t.Cleanup(func() { log.StandardLogger().ReplaceHooks(log.LevelHooks{}) })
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
				SendNow: func(context.Context, string, platforms.SendMessageRequest) error {
					if fail {
						return errors.New("rejected")
					}
					return nil
				},
			})
			if err := m.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			w := draftCall(m, "POST", "/api/session-drafts/"+draftID+"/start", `{"directory":"/repo","remoteId":"box","platform":"r-box:claudecode","prompt":"private words","send":{"message":"private words"}}`)
			if w.Code != http.StatusAccepted {
				t.Fatal(w.Code, w.Body.String())
			}
			m.Finalize()
			var line *log.Entry
			for _, entry := range hook.AllEntries() {
				if entry.Message == "session setup finished" {
					line = entry
				}
			}
			if line == nil {
				t.Fatal("setup left no timing line")
			}
			if line.Level != log.InfoLevel || line.Data["session_id"] != draftID || line.Data["platform"] != "r-box:claudecode" || line.Data["failed"] != fail {
				t.Errorf("unexpected line: %s %v", line.Level, line.Data)
			}
			if _, ok := line.Data["duration_ms"].(int64); !ok {
				t.Errorf("no duration in %v", line.Data)
			}
			timings, _ := line.Data["timings"].(string)
			for _, phase := range []string{"launch_wait;dur=", "runtime_ready;dur=", "first_prompt;dur="} {
				if !strings.Contains(timings, phase) {
					t.Errorf("timings %q miss %s", timings, phase)
				}
			}
			if text, _ := line.String(); strings.Contains(text, "private words") {
				t.Error("the prompt leaked into the log")
			}
		})
	}
}
