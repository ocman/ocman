package module

import (
	"context"
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
)

func TestBusDeliversInOrderAndSurvivesPanics(t *testing.T) {
	var b Bus
	var got []string
	b.OnSessionIdle(func(_ context.Context, e SessionIdle) { got = append(got, "first:"+e.SessionID) })
	b.OnSessionIdle(func(context.Context, SessionIdle) { panic("boom") })
	b.OnSessionIdle(func(_ context.Context, e SessionIdle) { got = append(got, "last:"+e.Platform) })
	b.PublishSessionIdle(t.Context(), SessionIdle{Platform: "opencode", SessionID: "s1"})
	if len(got) != 2 || got[0] != "first:s1" || got[1] != "last:opencode" {
		t.Fatalf("delivered %v", got)
	}
}

func TestBusDoesNotLogPanicValues(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks) })
	hook := test.NewGlobal()
	var b Bus
	b.OnFirstPromptAdded(func(_ context.Context, e FirstPromptAdded) { panic(e.Prompt) })
	b.PublishFirstPromptAdded(t.Context(), FirstPromptAdded{Prompt: "a user's prompt"})
	entry := hook.LastEntry()
	if entry == nil || entry.Data["panic"] != nil || entry.Data["type"] != "string" || entry.Data["stack"] == nil {
		t.Fatalf("entry = %+v", entry)
	}
}
