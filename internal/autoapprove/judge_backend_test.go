package autoapprove

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestJudgeWithoutBackendNeedsUser(t *testing.T) {
	for _, backend := range []*PermissionJudge{
		nil,
		{},
		{openCodePort: func(string) string { return "" }},
	} {
		var judge Judge = backend
		result := judge.JudgeWithCallback(t.Context(), "/project", "read", nil, nil, nil, nil)
		if result.Verdict != verdictNeedsUser || result.EvaluationFailed {
			t.Fatalf("result=%+v", result)
		}
	}
	for _, selection := range []string{"nil judge", "no port discovery", "no running instance", "selector unavailable"} {
		t.Run(selection, func(t *testing.T) {
			recorder := &needsUserRecorder{}
			store := &lifecycleStore{}
			s := &Service{deps: Deps{
				Store:           store,
				DefaultEnabled:  true,
				SessionDir:      func(string) (string, error) { return "/project", nil },
				PromptNeedsUser: recorder.deps(),
			}}
			switch selection {
			case "no port discovery":
				s.judge = &PermissionJudge{}
			case "no running instance":
				s.judge = &PermissionJudge{openCodePort: func(string) string { return "" }}
			case "selector unavailable":
				s.deps.SelectJudge = func(id platforms.ID, directory string) Judge {
					if id != "other" || directory != "/project" {
						t.Fatalf("selection target=%s %s", id, directory)
					}
					return nil
				}
			}
			adapter := &fakePlatform{respondPermissionFn: func(platforms.RespondPermissionRequest) error {
				t.Fatal("unavailable judge must leave the permission unanswered")
				return nil
			}}
			s.backgroundAutoApprove(t.Context(), "other", adapter, "session", "permission", askedPermission{platformID: "other", permission: "read"})
			verdict, ok := lookupJudged(s, "session", "permission")
			if !ok || verdict != verdictNeedsUser || len(recorder.calls) != 1 {
				t.Fatalf("verdict=%s, ok=%v, needs-user=%v", verdict, ok, recorder.calls)
			}
			row := store.waitFor(t, "permission", func(row state.PermissionLifecycle) bool { return row.JudgeCompletedAt > 0 })
			if row.EvaluationResult != state.PermissionEvaluationError || row.Resolution != "" {
				t.Fatalf("unavailable backend must not count as an unsafe verdict or resolve the prompt: %+v", row)
			}
			var events []string
			s.deps.BroadcastGlobalEvent = func(event string, _ []byte) { events = append(events, event) }
			s.SurfacePermissionNotification("session", "permission")
			if len(events) != 1 || events[0] != "ocman.permission.flagged" {
				t.Fatalf("events=%v", events)
			}
			var replay strings.Builder
			s.RegisterSink("session", &replay, nil)
			s.replayAutoApproveState("session", "permission", "read", nil)
			if !strings.Contains(replay.String(), "ocman.permission.flagged") {
				t.Fatalf("needs-user verdict was not replayed: %s", replay.String())
			}
		})
	}
}

type recordingJudge struct {
	calls   int
	onJudge func()
}

func (j *recordingJudge) JudgeWithCallback(context.Context, string, string, []string, map[string]any, []PromptSection, func(string)) JudgeResult {
	j.calls++
	if j.onJudge != nil {
		j.onJudge()
	}
	return JudgeResult{Verdict: verdictSafe, Reasoning: "Read only."}
}

func TestOptOutDuringReviewLeavesPermissionPending(t *testing.T) {
	enabled := true
	judge := &recordingJudge{onJudge: func() { enabled = false }}
	var needsUser bool
	s := NewService(Deps{
		DefaultEnabledFunc: func() bool { return enabled },
		SessionDir:         func(string) (string, error) { return "/project", nil },
		SelectJudge:        func(platforms.ID, string) Judge { return judge },
		PromptNeedsUser:    func(string, string, string, string) { needsUser = true },
	})
	adapter := &fakePlatform{respondPermissionFn: func(platforms.RespondPermissionRequest) error {
		t.Fatal("reviewer approved after opt-out")
		return nil
	}}
	s.backgroundAutoApprove(t.Context(), "other", adapter, "session", "pending", askedPermission{
		platformID: "other", permission: "bash", metadata: map[string]any{"command": "ls"},
	})
	if judge.calls != 1 || !needsUser {
		t.Fatalf("judge calls = %d, manual review = %t", judge.calls, needsUser)
	}
}

func TestReviewerNotificationDoesNotHoldSettingsGate(t *testing.T) {
	store := statetest.Open(t)
	judge := &recordingJudge{}
	notified := false
	s := NewService(Deps{
		DefaultEnabled: true,
		Store:          store,
		SessionDir:     func(string) (string, error) { return "/project", nil },
		SelectJudge:    func(platforms.ID, string) Judge { return judge },
		BroadcastPermissionResolved: func(_, _, _, reason string) {
			if reason != "auto-approved" {
				return
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			unlock, err := store.LockAutoApprove(ctx)
			if err != nil {
				t.Errorf("notification still holds settings gate: %v", err)
				return
			}
			defer unlock()
			notified = true
		},
	})
	// Join the audit writes before the store closes; a late one logs a warning
	// that another test could catch.
	t.Cleanup(s.Shutdown)
	s.SetJudgeDelayMs(0)
	if err := store.SetJudgeDelayMs(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	adapter := &fakePlatform{respondPermissionFn: func(platforms.RespondPermissionRequest) error { return nil }}
	s.backgroundAutoApprove(t.Context(), "other", adapter, "session", "pending", askedPermission{
		platformID: "other", permission: "bash", metadata: map[string]any{"command": "ls"},
	})
	if !notified {
		t.Fatal("approval notification did not run with the settings gate released")
	}
}

func TestSafeCommandCachePrecedesBackendSelection(t *testing.T) {
	backend := &recordingJudge{}
	selections, replies := 0, 0
	s := &Service{deps: Deps{
		DefaultEnabled: true,
		SessionDir:     func(string) (string, error) { return "/project", nil },
		SelectJudge: func(platforms.ID, string) Judge {
			selections++
			return backend
		},
	}}
	adapter := &fakePlatform{respondPermissionFn: func(platforms.RespondPermissionRequest) error { replies++; return nil }}
	asked := askedPermission{platformID: "other", permission: "bash", metadata: map[string]any{"command": "ls"}}
	s.backgroundAutoApprove(t.Context(), "other", adapter, "session", "first", asked)
	s.backgroundAutoApprove(t.Context(), "other", adapter, "session", "cached", asked)
	if selections != 1 || backend.calls != 1 || replies != 2 {
		t.Fatalf("selections=%d, backend calls=%d, replies=%d", selections, backend.calls, replies)
	}
	// A different request selects a backend again, rather than reusing a
	// process-wide choice made for the first permission.
	asked.metadata = map[string]any{"command": "pwd"}
	s.backgroundAutoApprove(t.Context(), "other", adapter, "session", "different", asked)
	if selections != 2 || backend.calls != 2 || replies != 3 {
		t.Fatalf("selections=%d, backend calls=%d, replies=%d", selections, backend.calls, replies)
	}
}

func TestJudgePanicValueIsNotLogged(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks) })
	hook := logtest.NewGlobal()
	if result := evaluateJudge(t.Context(), func() JudgeResult { panic("a user's command") }); !result.EvaluationFailed {
		t.Fatalf("result = %+v", result)
	}
	entry := hook.LastEntry()
	if entry == nil || entry.Data["panic"] != nil || entry.Data["type"] != "string" || entry.Data["stack"] == nil {
		t.Fatalf("entry = %+v", entry)
	}
}

type panickingJudge struct{}

func (panickingJudge) JudgeWithCallback(context.Context, string, string, []string, map[string]any, []PromptSection, func(string)) JudgeResult {
	panic("malformed judge reply")
}

// A panicking judge made no safety assessment, so it is a failed evaluation
// like an unreachable backend. Recovering only around the whole goroutine
// skipped the lifecycle completion and the unsafe-verdict path: the status
// was dropped, a connected browser stayed "checking", and the prompt was
// never reported as needing the user.
func TestPanickingJudgeLeavesThePromptForTheUser(t *testing.T) {
	var mu sync.Mutex
	var needs []string
	store := &lifecycleStore{}
	s := NewService(Deps{
		Store:          store,
		DefaultEnabled: true,
		SessionDir:     func(string) (string, error) { return "/project", nil },
		SelectJudge:    func(platforms.ID, string) Judge { return panickingJudge{} },
		PromptNeedsUser: func(platformID, sessionID, kind, requestID string) {
			mu.Lock()
			needs = append(needs, platformID+"|"+sessionID+"|"+kind+"|"+requestID)
			mu.Unlock()
		},
	})
	var sink strings.Builder
	s.RegisterSink("session", &sink, nil)
	s.Ensure("other", &fakePlatform{respondPermissionFn: func(platforms.RespondPermissionRequest) error {
		t.Error("a panicking judge must leave the permission unanswered")
		return nil
	}}, "session", "permission", "bash", []string{"ls"}, map[string]any{"command": "ls"})
	s.jobs.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(needs) != 1 || needs[0] != "other|session|permission|permission" {
		t.Fatalf("needs-user = %v", needs)
	}
	if verdict, ok := lookupJudged(s, "session", "permission"); !ok || verdict != verdictUnsafe {
		t.Fatalf("verdict = %q, %v; want the failure recorded", verdict, ok)
	}
	if !strings.Contains(sink.String(), "event: ocman.permission.flagged") {
		t.Fatalf("sink never left the checking state: %s", sink.String())
	}
	row := store.waitFor(t, "permission", func(row state.PermissionLifecycle) bool { return row.JudgeCompletedAt > 0 })
	if row.EvaluationResult != state.PermissionEvaluationError || row.Resolution != "" {
		t.Fatalf("lifecycle = %+v; want an evaluation error, unresolved", row)
	}
}

func TestOpenCodeJudgeThroughInterface(t *testing.T) {
	server := fakeLifecycleJudgeServer(t, `{"verdict":"safe","reasoning":"Read only."}`, false)
	_, port, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	var backend Judge = &PermissionJudge{
		openCodePort: func(string) string { return port },
		httpClient:   server.Client(),
	}
	created := false
	result := backend.JudgeWithCallback(t.Context(), "/project", "read", nil, nil, nil, func(string) { created = true })
	if !created || result.Verdict != verdictSafe || result.EvaluationFailed || result.SessionID != "" || result.Reasoning != "Read only." {
		t.Fatalf("created=%v, result=%+v", created, result)
	}
}

func fakeLifecycleJudgeServer(t *testing.T, response string, failCreate bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/session":
			if failCreate {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{"id":"judge"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/session/session/message":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodGet && r.URL.Path == "/session/judge/message":
			_, _ = w.Write([]byte(`[{"info":{"role":"assistant","finish":"stop"},"parts":[{"type":"text","text":` + quotedJSON(response) + `}]}]`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
}

func quotedJSON(value string) string {
	b, _ := json.Marshal(value)
	return string(b)
}

func TestJudgeFailureNamesPermission(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks) })
	hook := logtest.NewGlobal()
	ctx := withJudgeLog(t.Context(), log.Fields{"platform": "claudecode", "session_id": "s1", "permission_id": "p1"})
	ClaudeJudge{CLI: "/missing"}.JudgeWithCallback(ctx, "", "bash", nil, nil, nil, nil)
	logInvalidVerdict(ctx, false)
	entries := hook.AllEntries()
	if len(entries) != 2 {
		t.Fatalf("entries = %v", entries)
	}
	for _, entry := range entries {
		if entry.Data["session_id"] != "s1" || entry.Data["permission_id"] != "p1" || entry.Data["platform"] != "claudecode" {
			t.Errorf("entry = %+v", entry)
		}
	}
}
