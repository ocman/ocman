package pluginsmod

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

type controlTestSessions struct {
	Sessions
	platform string
	aborted  []platforms.AbortRequest
	replies  []platforms.RespondPermissionRequest
	replyErr error
}

func (s *controlTestSessions) Abort(_ context.Context, platform string, req platforms.AbortRequest) error {
	s.platform, s.aborted = platform, append(s.aborted, req)
	return nil
}

func (s *controlTestSessions) RespondPermission(_ context.Context, platform string, req platforms.RespondPermissionRequest) error {
	s.platform, s.replies = platform, append(s.replies, req)
	return s.replyErr
}

// livePlatform answers prompts from the running instance, like OpenCode.
type livePlatform struct {
	*platformtest.Fake
	live []platforms.LivePrompt
}

func (p livePlatform) RefreshPermissions(context.Context, string) ([]platforms.LivePrompt, error) {
	return p.live, nil
}

func controlFixture(t *testing.T, adapter platforms.Platform) (sessionControl, *controlTestSessions) {
	t.Helper()
	store, sessions := openPluginStore(t), new(controlTestSessions)
	finish := func(plugin, run, session string, runErr error) {
		if _, claimed, err := store.reserveSessionRun(t.Context(), plugin, run, "/repo", plugins.SessionRunParams{Prompt: "go"}); err != nil || !claimed {
			t.Fatalf("reserve %s: %v", run, err)
		}
		if err := store.finishSessionRun(t.Context(), plugin, run, session, runErr); err != nil {
			t.Fatal(err)
		}
	}
	finish("plugin-a", "build-1", "ses-a", nil)
	finish("plugin-a", "failed", "", errors.New("no session"))
	if err := store.LinkPluginSession(t.Context(), "fake", "ses-a", "plugin-a"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.reserveSessionRun(t.Context(), "plugin-a", "launching", "/repo", plugins.SessionRunParams{Prompt: "go"}); err != nil {
		t.Fatal(err)
	}
	return sessionControl{&Module{plugins: store, deps: Deps{
		Sessions: sessions,
		Adapter: func(_ context.Context, platform, session string) (platforms.Platform, bool) {
			return adapter, platform == "fake" && session == "ses-a"
		},
	}}}, sessions
}

func permissionPrompt(id string) platforms.LivePrompt {
	return platforms.LivePrompt{"id": id, "permission": "bash", "patterns": []string{"git push"}, "metadata": map[string]any{"command": "git push secret"}}
}

func TestSessionControlReachesOnlyTheRunsOfItsPlugin(t *testing.T) {
	for _, tc := range []struct {
		plugin, run string
		want        plugins.ErrorCategory
	}{
		{"plugin-b", "build-1", plugins.ErrorNotFound},
		{"plugin-a", "ses-a", plugins.ErrorNotFound},
		{"plugin-a", "failed", plugins.ErrorNotFound},
		{"plugin-a", "launching", plugins.ErrorUnavailable},
	} {
		t.Run(tc.plugin+" "+tc.run, func(t *testing.T) {
			c, sessions := controlFixture(t, livePlatform{Fake: new(platformtest.Fake), live: []platforms.LivePrompt{permissionPrompt("per")}})
			_, statusErr := c.Status(t.Context(), tc.plugin, tc.run)
			for name, err := range map[string]error{
				"status": statusErr, "abort": c.Abort(t.Context(), tc.plugin, tc.run),
				"respond": c.Respond(t.Context(), tc.plugin, tc.run, "per", "once"),
			} {
				if err == nil || plugins.RequestError(err).Category != tc.want {
					t.Errorf("%s: %v, want %s", name, err, tc.want)
				}
			}
			if len(sessions.aborted)+len(sessions.replies) != 0 {
				t.Fatal("refused control reached a session")
			}
		})
	}
}

func TestSessionControlStatus(t *testing.T) {
	rows := []db.Session{
		{ID: "ses-a", Directory: "/worktrees/feature", Status: db.StatusBusy, TimeUpdated: 10},
		{ID: "child", ParentID: "ses-a", TimeUpdated: 30},
		{ID: "other", TimeUpdated: 99},
	}
	fake := &platformtest.Fake{
		SessionList: rows,
		SessionFn: func(string) (*platforms.SessionDetail, error) {
			return &platforms.SessionDetail{Session: &rows[0]}, nil
		},
	}
	// The live instance knows the prompt; the observed cache does not.
	c, _ := controlFixture(t, livePlatform{Fake: fake, live: []platforms.LivePrompt{permissionPrompt("per")}})
	got, err := c.Status(t.Context(), "plugin-a", "build-1")
	want := plugins.SessionStatus{SessionID: "ses-a", Directory: "/worktrees/feature", State: "busy", UpdatedAt: 30, NeedsUser: true,
		Permissions: []plugins.SessionPermission{{ID: "per", Permission: "bash", Patterns: []string{"git push"}}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("status %+v, %v; want %+v", got, err, want)
	}

	rows[0].Status = db.StatusDone
	fake.ListQuestionsFn = func(string) ([]platforms.LivePrompt, error) { return []platforms.LivePrompt{{"id": "q"}}, nil }
	c, _ = controlFixture(t, fake)
	if got, err := c.Status(t.Context(), "plugin-a", "build-1"); err != nil || got.State != "idle" || !got.NeedsUser || got.Permissions != nil {
		t.Fatalf("question status %+v, %v", got, err)
	}

	// An unreadable prompt list must not look like a session without prompts.
	fake.ListQuestionsFn = func(string) ([]platforms.LivePrompt, error) { return nil, errors.New("offline") }
	if _, err := c.Status(t.Context(), "plugin-a", "build-1"); !errors.Is(err, plugins.ErrUnavailable) {
		t.Fatalf("unreadable prompts: %v", err)
	}
}

func TestSessionControlFollowsTheActiveExecution(t *testing.T) {
	c, sessions := controlFixture(t, nil)
	c.m.deps.Binding = func(context.Context, string, string) (SessionBinding, error) {
		return SessionBinding{"fake", "ses-a", "other", "ses-b"}, nil
	}
	c.m.deps.Adapter = func(_ context.Context, platform, session string) (platforms.Platform, bool) {
		return livePlatform{Fake: new(platformtest.Fake), live: []platforms.LivePrompt{permissionPrompt("per")}}, platform == "other" && session == "ses-b"
	}
	if err := c.Abort(t.Context(), "plugin-a", "build-1"); err != nil {
		t.Fatal(err)
	}
	if err := c.Respond(t.Context(), "plugin-a", "build-1", "per", "reject"); err != nil {
		t.Fatal(err)
	}
	if sessions.platform != "other" || len(sessions.aborted) != 1 || sessions.aborted[0].SessionID != "ses-b" {
		t.Fatalf("abort went to %s %+v", sessions.platform, sessions.aborted)
	}
	if want := (platforms.RespondPermissionRequest{SessionID: "ses-b", PermissionID: "per", Reply: "reject", ByPlugin: true, Prompt: permissionPrompt("per")}); len(sessions.replies) != 1 || !reflect.DeepEqual(sessions.replies[0], want) {
		t.Fatalf("replies %+v", sessions.replies)
	}
	err := c.Respond(t.Context(), "plugin-a", "build-1", "elsewhere", "once")
	if err == nil || plugins.RequestError(err).Category != plugins.ErrorNotFound || len(sessions.replies) != 1 {
		t.Fatalf("foreign prompt answered: %v", err)
	}
}

// An abort must not queue behind a run that is still launching.
func TestSessionControlJobsHaveTheirOwnLane(t *testing.T) {
	key := func(method string) string {
		return sessionJob{pluginID: "p", request: plugins.Request{Call: plugins.Call{Capability: "session", Method: method}}}.key()
	}
	if key("abort") == key("run") || key("run") != key("send") || key("abort") != key("respond") {
		t.Fatalf("lanes: run=%q send=%q abort=%q respond=%q", key("run"), key("send"), key("abort"), key("respond"))
	}
}

// A prompt can be answered between the pending check and the reply.
func TestSessionControlRespondReportsAPromptThatIsGone(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want plugins.ErrorCategory
	}{
		"missing":          {fmt.Errorf("reply: %w", platforms.ErrNotFound), plugins.ErrorNotFound},
		"upstream missing": {&platforms.UpstreamError{Status: http.StatusNotFound}, plugins.ErrorNotFound},
		"upstream refused": {&platforms.UpstreamError{Status: http.StatusConflict}, plugins.ErrorInternal},
		"transport":        {errors.New("connection reset"), plugins.ErrorInternal},
	} {
		t.Run(name, func(t *testing.T) {
			c, sessions := controlFixture(t, livePlatform{Fake: new(platformtest.Fake), live: []platforms.LivePrompt{permissionPrompt("per")}})
			sessions.replyErr = tc.err
			err := c.Respond(t.Context(), "plugin-a", "build-1", "per", "once")
			if err == nil || plugins.RequestError(err).Category != tc.want {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
		})
	}
}

// A subagent's prompt is answered in the session that asked, which is where its
// approval is tracked.
func TestSessionControlRespondAddressesTheAskingSession(t *testing.T) {
	prompt := permissionPrompt("per")
	prompt["sessionID"] = "child"
	c, sessions := controlFixture(t, livePlatform{Fake: new(platformtest.Fake), live: []platforms.LivePrompt{prompt}})
	if err := c.Respond(t.Context(), "plugin-a", "build-1", "per", "once"); err != nil {
		t.Fatal(err)
	}
	if len(sessions.replies) != 1 || sessions.replies[0].SessionID != "child" {
		t.Fatalf("replies %+v", sessions.replies)
	}
}

// activityPlatform lists sessions the way production does: without subagents.
type activityPlatform struct {
	livePlatform
	at  int64
	err error
}

func (p activityPlatform) SessionActivity(context.Context, string) (int64, error) { return p.at, p.err }

func TestSessionControlStatusCountsHiddenSubagentActivity(t *testing.T) {
	row := db.Session{ID: "ses-a", Status: db.StatusBusy, TimeUpdated: 10}
	fake := &platformtest.Fake{
		SessionList: []db.Session{row},
		SessionFn:   func(string) (*platforms.SessionDetail, error) { return &platforms.SessionDetail{Session: &row}, nil },
	}
	c, _ := controlFixture(t, activityPlatform{livePlatform: livePlatform{Fake: fake}, at: 40})
	if got, err := c.Status(t.Context(), "plugin-a", "build-1"); err != nil || got.UpdatedAt != 40 {
		t.Fatalf("status %+v, %v; want the subagent's update", got, err)
	}
	c, _ = controlFixture(t, activityPlatform{livePlatform: livePlatform{Fake: fake}, err: errors.New("offline")})
	if _, err := c.Status(t.Context(), "plugin-a", "build-1"); !errors.Is(err, plugins.ErrUnavailable) {
		t.Fatalf("unreadable activity: %v", err)
	}
}

// stoppedPlatform cannot refresh prompts, like OpenCode without an instance.
type stoppedPlatform struct {
	*platformtest.Fake
	status db.SessionStatus
	err    error
}

func (p stoppedPlatform) RefreshPermissions(context.Context, string) ([]platforms.LivePrompt, error) {
	return nil, p.err
}

func (p stoppedPlatform) SessionLifecycle(context.Context, string) (*platforms.SessionLifecycle, error) {
	return &platforms.SessionLifecycle{Status: p.status}, nil
}

func TestSessionControlStatusOfAStoppedRuntime(t *testing.T) {
	stopped := fmt.Errorf("no instance: %w", platforms.ErrNotRunning)
	for _, tc := range []struct {
		name   string
		status db.SessionStatus
		err    error
		want   string // empty means unavailable
	}{
		{"interrupted", db.StatusInterrupted, stopped, "interrupted"},
		{"finished", db.StatusWaiting, stopped, "idle"},
		{"failed", db.StatusError, stopped, "error"},
		{"still observed running", db.StatusBusy, stopped, ""},
		{"still observed limited", db.StatusLimited, stopped, ""},
		{"instance not answering", db.StatusInterrupted, platforms.ErrPlatformUnreachable, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := db.Session{ID: "ses-a", TimeUpdated: 10}
			fake := &platformtest.Fake{
				SessionList: []db.Session{row},
				SessionFn:   func(string) (*platforms.SessionDetail, error) { return &platforms.SessionDetail{Session: &row}, nil },
				// The cache keeps prompts of the process that is gone.
				ListQuestionsFn: func(string) ([]platforms.LivePrompt, error) { return []platforms.LivePrompt{{"id": "q"}}, nil },
			}
			c, sessions := controlFixture(t, stoppedPlatform{Fake: fake, status: tc.status, err: tc.err})
			got, err := c.Status(t.Context(), "plugin-a", "build-1")
			if tc.want == "" {
				if !errors.Is(err, plugins.ErrUnavailable) {
					t.Fatalf("ambiguous status reported: %+v, %v", got, err)
				}
			} else if err != nil || got.State != tc.want || got.NeedsUser || got.Permissions != nil {
				t.Fatalf("status %+v, %v; want %s without prompts", got, err, tc.want)
			}
			// A reply never relies on the inference.
			if err := c.Respond(t.Context(), "plugin-a", "build-1", "per", "once"); !errors.Is(err, plugins.ErrUnavailable) || len(sessions.replies) != 0 {
				t.Fatalf("respond without a live instance: %v", err)
			}
		})
	}
}
