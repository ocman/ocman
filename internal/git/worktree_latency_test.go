package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/testutil"
)

func TestWorktreeRemoteTransportPipeLatency(t *testing.T) {
	upstream := initTestRepo(t)
	repo := filepath.Join(t.TempDir(), "checkout")
	gitRun(t, upstream, "clone", upstream, repo)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	// Like git's SSH/credential helper, this child inherits the output pipe.
	// Killing the parent alone must not leave setup waiting for the pipe's EOF.
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$3\" = ls-remote ]; then sleep 4 & wait; exit; fi\nexec %q \"$@\"\n", realGit)
	testutil.WriteScript(t, filepath.Join(bin, "git"), script)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	start := time.Now()
	_, err = CreateWorktree(t.Context(), CreateWorktreeRequest{RepoRoot: repo, Branch: "pipe", NewBranch: true})
	elapsed := time.Since(start)
	t.Logf("setup with inherited transport pipe: %s", elapsed)
	if err != nil || elapsed >= 3*time.Second {
		t.Fatalf("transport pipe delayed setup: %s, %v", elapsed, err)
	}
}

func TestWorktreeRefreshCallerCancellation(t *testing.T) {
	upstream := initTestRepo(t)
	repo := filepath.Join(t.TempDir(), "checkout")
	gitRun(t, upstream, "clone", upstream, repo)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := freshWorktreeBase(ctx, repo, ""); err == nil {
		t.Fatal("caller cancellation must not become a cached-base success")
	}
}
