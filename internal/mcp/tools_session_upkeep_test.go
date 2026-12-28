package mcp_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/mcptest"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/testutil"
)

type fakeSessionUpkeeper struct {
	fakeSessionService
	calls  []string
	until  time.Time
	forked internalmcp.ForkedSession
	caller *internalmcp.SessionCaller
	err    error
}

func (f *fakeSessionUpkeeper) record(parts ...string) {
	f.calls = append(f.calls, strings.Join(parts, "|"))
}

func (f *fakeSessionUpkeeper) CompactSession(_ context.Context, platform, id string, caller *internalmcp.SessionCaller) (internalmcp.CompactingSession, error) {
	f.caller = caller
	f.record("compact", platform, id)
	return internalmcp.CompactingSession{Platform: platform, SessionID: id, Compacting: true}, f.err
}

func (f *fakeSessionUpkeeper) ForkSession(_ context.Context, platform, id, messageID string, caller *internalmcp.SessionCaller) (internalmcp.ForkedSession, error) {
	f.caller = caller
	f.record("fork", platform, id, messageID)
	return f.forked, f.err
}

func (f *fakeSessionUpkeeper) SnoozeSession(_ context.Context, platform, id string, until time.Time) (internalmcp.SnoozedSession, error) {
	f.record("snooze", platform, id)
	f.until = until
	return internalmcp.SnoozedSession{Platform: platform, SessionID: id, Snoozed: true, Until: until.UTC().Format(time.RFC3339)}, f.err
}

func (f *fakeSessionUpkeeper) UnsnoozeSession(_ context.Context, platform, id string) (internalmcp.SnoozedSession, error) {
	f.record("unsnooze", platform, id)
	return internalmcp.SnoozedSession{Platform: platform, SessionID: id}, f.err
}

func upkeepServer(t *testing.T, svc *fakeSessionUpkeeper) *mcptest.Server {
	t.Helper()
	srv, err := mcptest.NewServer(t, internalmcp.ServerTools(internalmcp.Deps{SessionService: svc})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv
}

func TestSessionUpkeepActions(t *testing.T) {
	svc := &fakeSessionUpkeeper{forked: internalmcp.ForkedSession{Platform: "claudecode", SessionID: "new"}}
	srv := upkeepServer(t, svc)
	for _, test := range []struct {
		args map[string]any
		call string
		want []string
	}{
		{map[string]any{"action": "compact"}, "compact||ses", []string{`"compacting": true`}},
		{map[string]any{"action": "compact", "platform": " r-machine:codex "}, "compact|r-machine:codex|ses", nil},
		{map[string]any{"action": "fork"}, "fork||ses|", []string{`"session_id": "new"`, `"url": "/session/new?platform=claudecode"`}},
		{map[string]any{"action": "fork", "message_id": " msg_1 "}, "fork||ses|msg_1", nil},
		{map[string]any{"action": "snooze", "until": "2030-01-31T09:00:00+01:00"}, "snooze||ses", []string{`"snoozed": true`, `"until": "2030-01-31T08:00:00Z"`}},
		{map[string]any{"action": "unsnooze"}, "unsnooze||ses", []string{`"snoozed": false`}},
	} {
		svc.calls = nil
		test.args["session_id"] = " ses "
		result := testutil.CallTool(t, srv, "sessions", test.args)
		text := testutil.ResultText(result)
		if result.IsError || !slices.Equal(svc.calls, []string{test.call}) {
			t.Fatalf("%v: result = %q, calls = %v", test.args, text, svc.calls)
		}
		for _, want := range test.want {
			if !strings.Contains(text, want) {
				t.Fatalf("%v: result %q misses %s", test.args, text, want)
			}
		}
	}
	if want := time.Date(2030, 1, 31, 8, 0, 0, 0, time.UTC); !svc.until.Equal(want) {
		t.Fatalf("until = %v", svc.until)
	}
}

// Compact authorizes and fork links the session the transport names.
func TestSessionUpkeepForwardsTheCaller(t *testing.T) {
	svc := &fakeSessionUpkeeper{forked: internalmcp.ForkedSession{Platform: "claudecode", SessionID: "new"}}
	srv := upkeepServer(t, svc)
	call := func(action string, caller any) *mcplib.CallToolResult {
		t.Helper()
		result, err := srv.Client().CallTool(t.Context(), mcplib.CallToolRequest{Params: mcplib.CallToolParams{
			Name:      "sessions",
			Arguments: map[string]any{"action": action, "session_id": "ses"},
			Meta:      &mcplib.Meta{AdditionalFields: map[string]any{"ai.opencode/sessionID": caller}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	for _, action := range []string{"compact", "fork"} {
		svc.calls, svc.caller = nil, nil
		result := call(action, "ses_caller")
		if want := (internalmcp.SessionCaller{Kind: "opencode", SessionID: "ses_caller"}); result.IsError || svc.caller == nil || *svc.caller != want {
			t.Fatalf("%s: result = %q, caller = %+v", action, testutil.ResultText(result), svc.caller)
		}
		svc.calls = nil
		if result := call(action, " "); !result.IsError || len(svc.calls) != 0 {
			t.Fatalf("%s with an invalid caller: result = %q, calls = %v", action, testutil.ResultText(result), svc.calls)
		}
	}
}

func TestSessionUpkeepRejectsMalformedArguments(t *testing.T) {
	svc := &fakeSessionUpkeeper{}
	srv := upkeepServer(t, svc)
	const format = "until must be an RFC 3339 time with a UTC offset"
	for _, test := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"action": "compact"}, "session_id is required"},
		{map[string]any{"action": "fork", "session_id": " "}, "session_id is required"},
		{map[string]any{"action": "unsnooze", "session_id": "x", "platform": true}, "platform must be a string"},
		{map[string]any{"action": "fork", "session_id": "x", "message_id": " "}, "message_id must be a non-empty string"},
		{map[string]any{"action": "fork", "session_id": "x", "message_id": 4}, "message_id must be a non-empty string"},
		{map[string]any{"action": "snooze", "session_id": "x"}, "until is required"},
		{map[string]any{"action": "snooze", "session_id": "x", "until": "tomorrow"}, format},
		{map[string]any{"action": "snooze", "session_id": "x", "until": "2030-01-31T09:00:00"}, format},
		{map[string]any{"action": "snooze", "session_id": "x", "until": 1900000000000}, format},
	} {
		result := testutil.CallTool(t, srv, "sessions", test.args)
		if text := testutil.ResultText(result); !result.IsError || !strings.Contains(text, test.want) || len(svc.calls) != 0 {
			t.Fatalf("%v: result = %q, calls = %v", test.args, text, svc.calls)
		}
	}
}

func TestSessionUpkeepErrors(t *testing.T) {
	svc := &fakeSessionUpkeeper{}
	srv := upkeepServer(t, svc)
	check := func(action string, err error, want string) {
		t.Helper()
		svc.err = err
		result := testutil.CallTool(t, srv, "sessions", map[string]any{"action": action, "session_id": "x", "until": "2030-01-31T09:00:00Z"})
		if text := testutil.ResultText(result); !result.IsError || !strings.Contains(text, want) || strings.Contains(text, "private") {
			t.Fatalf("%s %v: result = %q", action, err, text)
		}
	}
	for _, action := range []string{"compact", "fork", "snooze", "unsnooze"} {
		for _, refusal := range internalmcp.UpkeepRefusals {
			check(action, refusal, refusal.Error())
		}
		check(action, platforms.ErrNotFound, "session not found")
		check(action, platforms.ErrRemoteOffline, "not reachable")
		check(action, internalmcp.ErrSessionChanging, internalmcp.ErrSessionChanging.Error())
		check(action, errors.New("private detail"), "session request failed")
	}
	check("fork", &platforms.CreationPendingError{SessionID: "ocm_maybe", Err: errors.New("private")}, "session ocm_maybe may exist")
	check("fork", errors.Join(platforms.ErrCreationRejected, errors.New("private")), "refused to fork")
	check("fork", errors.Join(platforms.ErrCreationRejected, platforms.ErrPlatformUnreachable), "not reachable")
	// A platform reports a session without messages as busy; retrying never helps.
	check("fork", errors.Join(platforms.ErrCreationRejected, platforms.ErrBusy), "may be busy or have no messages yet")
	owned := &platforms.BusyError{Message: "private", Cause: platforms.ErrSessionOwnedElsewhere}
	check("fork", errors.Join(platforms.ErrCreationRejected, owned), "another process")
	check("compact", owned, "another process")
	check("compact", &platforms.BusyError{Message: "private"}, "is busy")
	check("fork", errors.Join(internalmcp.ErrForkUncertain, platforms.ErrPlatformUnreachable), "may exist; look for it with list")
	check("fork", context.DeadlineExceeded, "did not answer in time")
	check("fork", errors.Join(internalmcp.ErrInvalidSessionCreate), "invalid session request")
	svc.forked = internalmcp.ForkedSession{Platform: "opencode", SessionID: "new"}
	check("fork", errors.New("private"), "session new was forked, but saving its creator link failed")
}

func TestSessionUpkeepUnavailable(t *testing.T) {
	srv := sessionServer(t, &fakeSessionService{})
	for _, action := range []string{"compact", "fork", "snooze", "unsnooze"} {
		result := testutil.CallTool(t, srv, "sessions", map[string]any{"action": action, "session_id": "x", "until": "2030-01-31T09:00:00Z"})
		if !result.IsError || testutil.ResultText(result) != "session upkeep is unavailable" {
			t.Fatalf("%s: result = %q", action, testutil.ResultText(result))
		}
	}
}
