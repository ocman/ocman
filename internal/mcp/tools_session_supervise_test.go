package mcp_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcptest"
	"github.com/ocman/ocman/internal/db"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/testutil"
)

type fakeSessionSupervisor struct {
	fakeSessionService
	platform, id string
	timeout      time.Duration
	caller       *internalmcp.SessionCaller
	pending      internalmcp.PendingPrompts
	calls        int
	err          error
}

func (f *fakeSessionSupervisor) GetSession(_ context.Context, platform, id string, _ int) (*platforms.SessionDetail, error) {
	return &platforms.SessionDetail{Session: &db.Session{ID: id, Platform: platform}}, nil
}

func (f *fakeSessionSupervisor) SessionPrompts(_ context.Context, platform, id string) (internalmcp.PendingPrompts, error) {
	f.platform, f.id = platform, id
	return f.pending, f.err
}

func (f *fakeSessionSupervisor) WaitSession(_ context.Context, platform, id string, timeout time.Duration) (internalmcp.SessionWait, error) {
	f.platform, f.id, f.timeout = platform, id, timeout
	f.calls++
	return internalmcp.SessionWait{Platform: platform, SessionID: id, State: "busy", PendingPrompts: f.pending, TimedOut: true}, f.err
}

func (f *fakeSessionSupervisor) StopSession(_ context.Context, platform, id string, caller *internalmcp.SessionCaller) (internalmcp.StoppedSession, error) {
	f.platform, f.id, f.caller = platform, id, caller
	f.calls++
	return internalmcp.StoppedSession{Platform: platform, SessionID: id, Stopped: true}, f.err
}

func superviseServer(t *testing.T, svc *fakeSessionSupervisor) *mcptest.Server {
	t.Helper()
	srv, err := mcptest.NewServer(t, internalmcp.ServerTools(internalmcp.Deps{SessionService: svc})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv
}

func TestWaitSessionTool(t *testing.T) {
	svc := &fakeSessionSupervisor{pending: internalmcp.PendingPrompts{NeedsUser: true, Pending: []internalmcp.PendingPrompt{{Kind: "permission", Permission: "bash", Patterns: []string{"rm -rf build"}}}}}
	srv := superviseServer(t, svc)
	for _, test := range []struct {
		args map[string]any
		want time.Duration
	}{
		{map[string]any{}, 25 * time.Second},
		{map[string]any{"timeout_seconds": 5, "platform": "r-machine:claudecode"}, 5 * time.Second},
		{map[string]any{"timeout_seconds": 50}, 50 * time.Second},
	} {
		test.args["action"], test.args["session_id"] = "wait", " ses-1 "
		result := testutil.CallTool(t, srv, "sessions", test.args)
		text := testutil.ResultText(result)
		platform, _ := test.args["platform"].(string)
		if result.IsError || svc.id != "ses-1" || svc.platform != platform || svc.timeout != test.want {
			t.Fatalf("result = %q, service = %#v", text, svc)
		}
		for _, want := range []string{`"state": "busy"`, `"timed_out": true`, `"needs_user": true`, "rm -rf build"} {
			if !strings.Contains(text, want) {
				t.Fatalf("result %q misses %s", text, want)
			}
		}
	}
	for _, timeout := range []any{4, 51, "soon", 0} {
		before := svc.calls
		result := testutil.CallTool(t, srv, "sessions", map[string]any{"action": "wait", "session_id": "x", "timeout_seconds": timeout})
		if !result.IsError || testutil.ResultText(result) != "timeout_seconds must be between 5 and 50" || svc.calls != before {
			t.Fatalf("timeout %v: %q", timeout, testutil.ResultText(result))
		}
	}
}

func TestStopSessionToolPassesTransportCallerOnly(t *testing.T) {
	svc := &fakeSessionSupervisor{}
	result := testutil.CallTool(t, superviseServer(t, svc), "sessions", map[string]any{"action": "stop", "session_id": "ses-1", "platform": "opencode"})
	if text := testutil.ResultText(result); result.IsError || !strings.Contains(text, `"stopped": true`) || svc.id != "ses-1" || svc.caller != nil {
		t.Fatalf("result = %q, service = %#v", text, svc)
	}
}

func TestSuperviseSessionErrors(t *testing.T) {
	svc := &fakeSessionSupervisor{}
	srv := superviseServer(t, svc)
	for _, action := range []string{"wait", "stop"} {
		for _, test := range []struct {
			args map[string]any
			want string
		}{
			{map[string]any{}, "session_id is required"},
			{map[string]any{"session_id": " "}, "session_id is required"},
			{map[string]any{"session_id": "x", "platform": true}, "platform must be a string"},
		} {
			test.args["action"] = action
			result := testutil.CallTool(t, srv, "sessions", test.args)
			if !result.IsError || testutil.ResultText(result) != test.want || svc.calls != 0 {
				t.Fatalf("%s %#v: %q", action, test.args, testutil.ResultText(result))
			}
		}
	}
	for _, test := range []struct {
		err  error
		want string
	}{
		{platforms.ErrNotFound, "session not found"},
		{internalmcp.AmbiguousSessionError{Platforms: []string{"a", "b"}}, "pass platform"},
		{internalmcp.ErrStopUnverifiedCaller, "verified calling session"},
		{internalmcp.ErrStopNotCreator, "did not create this session"},
		{internalmcp.ErrSessionChanging, "retry shortly"},
		{platforms.ErrRemoteOffline, "not reachable"},
		{platforms.ErrNotRunning, "not reachable"},
		{platforms.ErrUnsupported, "does not support"},
		{context.DeadlineExceeded, "did not answer in time"},
		{errors.New("private detail"), "session request failed"},
	} {
		svc.err = test.err
		for _, action := range []string{"wait", "stop"} {
			result := testutil.CallTool(t, srv, "sessions", map[string]any{"action": action, "session_id": "x"})
			if text := testutil.ResultText(result); !result.IsError || !strings.Contains(text, test.want) || strings.Contains(text, "private") {
				t.Fatalf("%s %v: %q", action, test.err, text)
			}
		}
	}
	plain := sessionServer(t, &fakeSessionService{})
	for action, want := range map[string]string{"wait": "session waiting is unavailable", "stop": "session stopping is unavailable"} {
		result := testutil.CallTool(t, plain, "sessions", map[string]any{"action": action, "session_id": "x"})
		if !result.IsError || testutil.ResultText(result) != want {
			t.Fatalf("%s: %q", action, testutil.ResultText(result))
		}
	}
}

func TestGetSessionReportsPendingPrompts(t *testing.T) {
	svc := &fakeSessionSupervisor{pending: internalmcp.PendingPrompts{NeedsUser: true, Pending: []internalmcp.PendingPrompt{{Kind: "question", Questions: []internalmcp.PendingQuestion{{Question: "Which database?"}}}}}}
	srv := superviseServer(t, svc)
	args := map[string]any{"action": "get", "session_id": "ses-1", "platform": "opencode"}
	result := testutil.CallTool(t, srv, "sessions", args)
	if text := testutil.ResultText(result); result.IsError || !strings.Contains(text, `"needs_user": true`) || !strings.Contains(text, "Which database?") || svc.platform != "opencode" {
		t.Fatalf("get = %q", text)
	}
	// An unreadable prompt list must not hide the session.
	svc.err = platforms.ErrPlatformUnreachable
	result = testutil.CallTool(t, srv, "sessions", args)
	if text := testutil.ResultText(result); result.IsError || !strings.Contains(text, `"pending_unknown": true`) || !strings.Contains(text, `"id": "ses-1"`) {
		t.Fatalf("get with unreadable prompts = %q", text)
	}
}
