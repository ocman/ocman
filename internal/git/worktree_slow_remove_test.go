package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/testutil"
)

// Removing or restoring a checkout with a large dependency tree touches every
// file, so both get the checkout's budget and not the one for metadata commands.
func TestRemoveAndRestoreUseTheCheckoutLimit(t *testing.T) {
	removeRepo, removePath, _ := cleanupFixture(t)
	restoreRepo, restorePath, head := cleanupFixture(t)
	if err := RemoveWorktree(t.Context(), restoreRepo, restorePath, false); err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	testutil.WriteScript(t, filepath.Join(bin, "git"), fmt.Sprintf(`#!/bin/sh
if [ "$3" = worktree ] && { [ "$4" = remove ] || [ "$4" = add ]; }; then exec sleep 20; fi
exec %q "$@"
`, realGit))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// A caller that gives up still ends the command.
	short, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := RemoveWorktree(short, removeRepo, removePath, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled removal = %v", err)
	}

	limit := worktreeCheckoutTimeout
	if limit < 2*time.Minute {
		t.Errorf("checkout limit is %s, want at least 2m", limit)
	}
	// Shorter than the metadata limit, so only the checkout limit can end these
	// in time.
	worktreeCheckoutTimeout = 200 * time.Millisecond
	t.Cleanup(func() { worktreeCheckoutTimeout = limit })
	for name, run := range map[string]func() error{
		"removal": func() error { return RemoveWorktree(t.Context(), removeRepo, removePath, false) },
		"restore": func() error {
			return RestoreCleanupWorktree(t.Context(), restoreRepo, restorePath, "cleanup-test", head)
		},
	} {
		started := time.Now()
		if err := run(); !errors.Is(err, context.DeadlineExceeded) || time.Since(started) >= worktreeCommandTimeout {
			t.Errorf("%s ended after %s: %v", name, time.Since(started).Round(time.Second), err)
		}
	}
}
