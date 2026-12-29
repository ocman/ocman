package platforms_test

import (
	"io"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
)

type remoteKindFake struct{ *platformtest.Fake }

func (remoteKindFake) NativeKind() platforms.ID { return "codex" }

func TestLogTypeHookNamesPlatformType(t *testing.T) {
	logger := log.New()
	logger.SetOutput(io.Discard)
	hook := &platforms.LogTypeHook{}
	logger.AddHook(hook)
	written := &logtest.Hook{}
	logger.AddHook(written) // later hooks, like the log file, must see the type

	check := func(name string, fields log.Fields, field string, want any) {
		t.Helper()
		logger.WithFields(fields).Warn("test")
		if got := written.LastEntry().Data[field]; got != want {
			t.Errorf("%s: %s = %v, want %v", name, field, got, want)
		}
	}
	check("before registry", log.Fields{"platform": "claudecode"}, "platform_type", "claudecode")
	check("unresolved connection", log.Fields{"platform": "cnx_work"}, "platform_type", nil)

	registry := platforms.NewRegistry()
	hook.UseRegistry(registry)
	if err := registry.RegisterConnection("cnx_work", &platformtest.Fake{PlatformID: "claudecode"}); err != nil {
		t.Fatal(err)
	}
	remote := platforms.ID("r-owner:cnx_remote")
	if err := registry.RegisterConnection(remote, remoteKindFake{&platformtest.Fake{PlatformID: string(remote)}}); err != nil {
		t.Fatal(err)
	}
	check("connection", log.Fields{"platform": "cnx_work"}, "platform_type", "claudecode")
	check("typed ID", log.Fields{"platform": platforms.ID("cnx_work")}, "platform_type", "claudecode")
	check("platform_id", log.Fields{"platform_id": "cnx_work"}, "platform_type", "claudecode")
	check("created platform", log.Fields{"created_platform": "cnx_work"}, "created_platform_type", "claudecode")
	check("remote connection", log.Fields{"platform": remote}, "platform_type", "codex")
	check("remote built-in", log.Fields{"platform": "r-owner:opencode"}, "platform_type", "opencode")
	check("explicit type", log.Fields{"platform": "cnx_work", "platform_type": "given"}, "platform_type", "given")
	check("empty", log.Fields{"platform": ""}, "platform_type", nil)
	check("no platform", log.Fields{"session_id": "x"}, "platform_type", nil)

	// A disconnect is often the reason for the log line that follows it.
	registry.Unregister(remote)
	check("after unregister", log.Fields{"platform": remote}, "platform_type", "codex")
}

// Registration logs a refusal while holding the registry lock.
func TestLogTypeHookResolvesUnderRegistryLock(t *testing.T) {
	logger := log.StandardLogger()
	oldHooks := logger.ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { logger.ReplaceHooks(oldHooks) })
	registry := platforms.NewRegistry()
	hook := &platforms.LogTypeHook{}
	hook.UseRegistry(registry)
	logger.AddHook(hook)
	written := &logtest.Hook{}
	logger.AddHook(written)
	if err := registry.EnableCanonicalSessions(); err != nil {
		t.Fatal(err)
	}
	if err := registry.RegisterConnection("cnx_native", &platformtest.Fake{PlatformID: "codex"}); err == nil {
		t.Fatal("native adapter was accepted")
	}
	if entry := written.LastEntry(); entry == nil || entry.Data["platform_type"] != "codex" {
		t.Fatalf("refusal entry = %v, want platform_type codex", entry)
	}
}
