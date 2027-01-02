package startup

import (
	"context"
	"testing"
	"testing/synctest"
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

func TestBatchedPhasesLogOnlyASummaryAtInfo(t *testing.T) {
	logger := log.StandardLogger()
	level := logger.GetLevel()
	logger.SetLevel(log.DebugLevel)
	hook := logtest.NewLocal(logger)
	t.Cleanup(func() { logger.SetLevel(level); logger.ReplaceHooks(make(log.LevelHooks)) })

	synctest.Test(t, func(t *testing.T) {
		ctx, _ := New(t.Context())
		Report(ctx, "Reading inventory", 0, 0)
		time.Sleep(15 * time.Second)
		for range 9 {
			for _, phase := range []string{"Reconciling", "Linking"} {
				Report(ctx, phase, 0, 500)
				if phase == "Reconciling" {
					time.Sleep(200 * time.Millisecond)
				}
				Report(ctx, phase, 500, 500)
			}
		}
		MarkReady(ctx)
	})

	var info []*log.Entry
	debug := 0
	for _, entry := range hook.AllEntries() {
		switch entry.Level {
		case log.InfoLevel:
			info = append(info, entry)
		case log.DebugLevel:
			debug++
		}
	}
	if len(info) != 1 || info[0].Message != "startup finished" {
		t.Fatalf("info entries = %v, want only the summary", info)
	}
	if debug == 0 {
		t.Fatal("phase details are missing at debug level")
	}
	// Repeated visits to a phase add up; phases under a second are left out.
	if got, want := info[0].Data["slowest_phases"], "Reading inventory (15s), Reconciling (1.8s)"; got != want {
		t.Errorf("slowest_phases = %q, want %q", got, want)
	}
	if got := info[0].Data["elapsed"]; got != "16.8s" {
		t.Errorf("elapsed = %v", got)
	}
	if got := info[0].Data["state"]; got != "ready" {
		t.Errorf("state = %v", got)
	}
}

func TestPlatformLabelHidesTheMachine(t *testing.T) {
	for platform, want := range map[string]string{
		"codex":           "codex",
		"r-machine:codex": "remote codex",
		"":                "unattributed",
	} {
		if got := PlatformLabel(platform); got != want {
			t.Errorf("PlatformLabel(%q) = %q, want %q", platform, got, want)
		}
	}
}

func TestPlatformFieldFollowsThePhase(t *testing.T) {
	logger := log.StandardLogger()
	level := logger.GetLevel()
	logger.SetLevel(log.DebugLevel)
	hook := logtest.NewLocal(logger)
	t.Cleanup(func() { logger.SetLevel(level); logger.ReplaceHooks(make(log.LevelHooks)) })

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ctx, p := New(ctx)
		go p.Heartbeat(ctx)
		// Deferred preparation reports through a task as well.
		reported := 0
		ctx = WithReporter(ctx, func(string, int, int) { reported++ })

		connection := WithPlatform(ctx, "codex-work")
		Report(WithPlatform(connection, "codex"), "Reading", 0, 0)
		if got := hook.LastEntry().Data["platform"]; got != "codex-work" {
			t.Errorf("platform = %v, want the outer connection", got)
		}
		time.Sleep(6 * time.Second)
		if entry := hook.LastEntry(); entry.Level != log.InfoLevel || entry.Data["platform"] != "codex-work" {
			t.Errorf("heartbeat = %v %v, want the platform at info", entry.Level, entry.Data)
		}
		Report(WithPlatform(ctx, ""), "Migrating", 0, 0)
		if got, ok := hook.LastEntry().Data["platform"]; ok {
			t.Errorf("shared phase kept platform %v", got)
		}
		if reported != 2 {
			t.Errorf("reporter calls = %d, want 2", reported)
		}
	})
}
