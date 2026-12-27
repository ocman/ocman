package mcp_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcptest"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/testutil"
)

type fakeSessionQueuer struct {
	fakeSessionSender
	got string
	err error
}

func (f *fakeSessionQueuer) QueueSessionMessage(_ context.Context, caller *internalmcp.SessionCaller, platform, id, prompt string) (internalmcp.QueuedSession, error) {
	f.got = strings.Join([]string{"send", platform, id, prompt}, "|")
	return internalmcp.QueuedSession{Platform: platform, SessionID: id, Queued: true, MessageID: "q_1"}, f.err
}

func (f *fakeSessionQueuer) HeldSessionMessages(_ context.Context, _ *internalmcp.SessionCaller, platform, id string) (internalmcp.HeldMessages, error) {
	f.got = strings.Join([]string{"list", platform, id}, "|")
	return internalmcp.HeldMessages{Platform: platform, SessionID: id, Messages: []internalmcp.HeldMessage{}}, f.err
}

func (f *fakeSessionQueuer) CancelHeldMessage(_ context.Context, _ *internalmcp.SessionCaller, platform, id, messageID string) (internalmcp.CancelledMessage, error) {
	f.got = strings.Join([]string{"cancel", platform, id, messageID}, "|")
	return internalmcp.CancelledMessage{Platform: platform, SessionID: id, MessageID: messageID, Cancelled: true}, f.err
}

func TestSessionQueueActions(t *testing.T) {
	svc := &fakeSessionQueuer{}
	srv, err := mcptest.NewServer(t, internalmcp.ServerTools(internalmcp.Deps{SessionService: svc})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	call := func(args map[string]any) (string, bool) {
		svc.got = ""
		result := testutil.CallTool(t, srv, "sessions", args)
		return testutil.ResultText(result), result.IsError
	}
	for _, tc := range []struct {
		args     map[string]any
		got, out string
	}{
		{map[string]any{"action": "send", "session_id": " x ", "prompt": " go ", "queue": true}, "send||x| go ", `"message_id": "q_1"`},
		{map[string]any{"action": "queued", "session_id": "x", "platform": "p"}, "list|p|x", `"messages": []`},
		{map[string]any{"action": "cancel_queued", "session_id": "x", "platform": "p", "message_id": "q_1"}, "cancel|p|x|q_1", `"cancelled": true`},
	} {
		if text, isErr := call(tc.args); isErr || svc.got != tc.got || !strings.Contains(text, tc.out) {
			t.Fatalf("%v: got %q, result %q", tc.args, svc.got, text)
		}
	}
	// Without the flag, or with it false, send still delivers immediately.
	for i, args := range []map[string]any{{}, {"queue": false}} {
		args["action"], args["session_id"], args["prompt"] = "send", "x", "go"
		if text, isErr := call(args); isErr || svc.got != "" || svc.calls != i+1 || strings.Contains(text, "queued") {
			t.Fatalf("%v: queued %q, calls %d, result %q", args, svc.got, svc.calls, text)
		}
	}
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"action": "send", "session_id": "x", "prompt": "go", "queue": "true"}, "queue must be a boolean"},
		{map[string]any{"action": "send", "session_id": "x", "prompt": "go", "queue": nil}, "queue must be a boolean"},
		{map[string]any{"action": "queued"}, "session_id is required"},
		{map[string]any{"action": "queued", "session_id": " "}, "session_id is required"},
		{map[string]any{"action": "queued", "session_id": "x", "platform": 1}, "platform must be a string"},
		{map[string]any{"action": "cancel_queued", "session_id": "x"}, "message_id is required"},
		{map[string]any{"action": "cancel_queued", "session_id": "x", "message_id": " "}, "message_id is required"},
		{map[string]any{"action": "cancel_queued", "session_id": " ", "message_id": "q"}, "session_id is required"},
	} {
		before := svc.calls
		if text, isErr := call(tc.args); !isErr || text != tc.want || svc.got != "" || svc.calls != before {
			t.Fatalf("%v: result %q, reached %q", tc.args, text, svc.got)
		}
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{internalmcp.ErrHeldByOther, internalmcp.ErrHeldByOther.Error()},
		{platforms.ErrNotFound, "session not found"},
		{internalmcp.AmbiguousSessionError{Platforms: []string{"a", "b"}}, "session_id exists on multiple platforms (a, b); pass platform"},
		{errors.New("private detail"), "session request failed"},
	} {
		svc.err = tc.err
		if text, isErr := call(map[string]any{"action": "cancel_queued", "session_id": "x", "message_id": "q"}); !isErr || text != tc.want {
			t.Fatalf("%v: result %q", tc.err, text)
		}
	}
}

func TestSessionQueueUnavailable(t *testing.T) {
	srv := sessionServer(t, &fakeSessionService{})
	if result := testutil.CallTool(t, srv, "sessions", map[string]any{"action": "queued", "session_id": "x"}); !result.IsError || testutil.ResultText(result) != "session queues are unavailable" {
		t.Fatalf("result = %q", testutil.ResultText(result))
	}
}
