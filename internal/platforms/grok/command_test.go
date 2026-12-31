package grok

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/testutil"
)

// The supervisor runs the CLI with the user's home and sign-in, whatever its
// own environment says, and serves a session Ocman starts.
func TestProviderCommandRunsASessionInTheUsersGrokHome(t *testing.T) {
	if RunProviderCommand([]string{"provider", "antigravity"}) || RunProviderCommand(nil) {
		t.Fatal("Grok claimed an unrelated command")
	}
	dir := testutil.ShortTempDir(t, "gkp-")
	home, stateDir, socket, cli := filepath.Join(dir, "home"), filepath.Join(dir, "state"), filepath.Join(dir, "s"), filepath.Join(dir, "grok")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GROK_HOME", "/stale")
	testutil.WriteScript(t, cli, `#!/bin/sh
[ "$*" = --version ] && { echo 'grok 2.0.31 (test)'; exit 0; }
[ "$*" = '--no-auto-update agent --no-leader stdio' ] && [ "$GROK_HOME" = '`+home+`' ] || exit 1
OCMAN_GROK_TEST_PROCESS=1 exec '`+os.Args[0]+`' -test.run=TestGrokAgentProcess -- signed-in
`)
	args := append([]string{"--socket", socket, "--spool", filepath.Join(dir, "spool"), "--repo", dir}, providerCommand().Args(cli, home, stateDir)...)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- providerCommand().Serve(ctx, args) }()
	wait := func(what string, ready func() bool) {
		t.Helper()
		for !ready() {
			select {
			case err := <-done:
				t.Fatalf("supervisor exited before %s: %v", what, err)
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", what)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	var a *provider.Adapter
	wait("hello", func() bool { var err error; a, err = provider.New(ctx, socket); return err == nil })
	defer a.Close()
	created, err := a.CreateSession(ctx, platforms.CreateSessionRequest{Directory: dir})
	if err != nil || created.ID != managedID {
		t.Fatalf("create = %+v, %v", created, err)
	}
	if err := a.SendMessage(ctx, platforms.SendMessageRequest{SessionID: managedID, Message: "hi"}); err != nil {
		t.Fatal(err)
	}
	var life *platforms.SessionLifecycle
	wait("the answer", func() bool {
		var err error
		life, err = a.SessionLifecycle(ctx, managedID)
		return err == nil && life.Status != db.StatusBusy
	})
	if life.LatestMessageRole != "assistant" || life.LatestMessageID != managedID+":acp:1" {
		t.Fatalf("finished turn = %+v", life)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
