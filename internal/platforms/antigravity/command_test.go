package antigravity

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/testutil"
)

func TestProviderCommandProbesCLIWithoutStartingACP(t *testing.T) {
	if RunProviderCommand([]string{"provider", "codex"}) || RunProviderCommand(nil) {
		t.Fatal("Antigravity claimed an unrelated command")
	}
	dir := testutil.ShortTempDir(t, "agc-")
	socket := filepath.Join(dir, "s")
	cli := filepath.Join(dir, "agy")
	args := []string{"--socket", socket, "--spool", filepath.Join(dir, "spool"), "--repo", dir,
		"--agy-root", filepath.Join(dir, "native"), "--agy-state", filepath.Join(dir, "state"), "--agy", cli}
	for _, tc := range []struct {
		name, script, want string
		args               []string
	}{
		{name: "unknown option", args: []string{"--nonsense"}, want: "flag provided but not defined"},
		{name: "relative socket", args: []string{"--socket", "s"}, want: "requires absolute"},
		{name: "cannot run CLI", args: args, want: "checking Antigravity CLI version"},
		{name: "empty version", args: args, script: "#!/bin/sh\nexit 0\n", want: "no version reported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.script != "" {
				testutil.WriteScript(t, cli, tc.script)
			}
			if err := providerCommand().Serve(t.Context(), tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v; want %s", err, tc.want)
			}
		})
	}
	testutil.WriteScript(t, cli, "#!/bin/sh\n[ \"$*\" = --version ] || exit 1\nprintf '  1.5.25\\n'\n")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- providerCommand().Serve(ctx, args) }()
	for {
		a, err := provider.New(ctx, socket)
		if err == nil {
			if a.Hello().CLIVersion != "1.5.25" {
				t.Fatalf("hello = %+v", a.Hello())
			}
			a.Close()
			break
		}
		select {
		case err := <-done:
			t.Fatalf("provider exited before hello: %v", err)
		case <-ctx.Done():
			t.Fatalf("provider did not become ready: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
