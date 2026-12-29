package mcp_test

import (
	"context"
	"errors"
	"testing"

	mcptest "github.com/mark3labs/mcp-go/mcptest"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/testutil"
)

func TestSessionToolFailureIsLogged(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks) })
	hook := logtest.NewGlobal()
	cause := errors.New("private detail")
	srv, err := mcptest.NewServer(t, internalmcp.ServerTools(internalmcp.Deps{SessionService: &fakeSessionSender{sendErr: cause}})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	testutil.CallTool(t, srv, "sessions", map[string]any{"action": "send", "session_id": "s1", "platform": "opencode", "prompt": "SECRET"})
	entry := hook.LastEntry()
	if entry == nil {
		t.Fatal("nothing logged")
	}
	logged, _ := entry.Data[log.ErrorKey].(error)
	if entry.Data["tool"] != "sessions" || entry.Data["action"] != "send" || entry.Data["session_id"] != "s1" ||
		entry.Data["platform"] != "opencode" || !errors.Is(logged, cause) || len(entry.Data) != 5 {
		t.Fatalf("entry = %+v", entry)
	}
}

func TestRequestFailedIgnoresGoneCaller(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks) })
	hook := logtest.NewGlobal()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if res := internalmcp.RequestFailed(ctx, "inbox", "recall", "inbox request failed", context.Canceled, nil); !res.IsError {
		t.Fatal("not an error result")
	}
	if entries := hook.AllEntries(); len(entries) != 0 {
		t.Fatalf("logged %v", entries)
	}
}
