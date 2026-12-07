package startup

import (
	"context"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func TestProgressHeartbeatWhileStatementIsBusy(t *testing.T) {
	hook := logtest.NewLocal(log.StandardLogger())
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(make(log.LevelHooks)) })
	ctx, cancel := context.WithCancel(t.Context())
	ctx, p := New(ctx)
	done := make(chan struct{})
	go func() { defer close(done); p.Heartbeat(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	for deadline := time.Now().Add(7 * time.Second); len(hook.AllEntries()) == 0; {
		if time.Now().After(deadline) {
			t.Fatal("no heartbeat while SQL is busy")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if hook.LastEntry().Message != "startup progress" {
		t.Fatal("unexpected heartbeat")
	}
	p.finish("ready", "Ready")
}
