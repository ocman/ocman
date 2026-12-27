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
// file, so on a slow disk it outlasts the budget for metadata commands.
func TestSlowRemoveAndRestoreFinish(t *testing.T) {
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
	// Delay the work itself, so a command killed early leaves it undone.
	testutil.WriteScript(t, filepath.Join(bin, "git"), fmt.Sprintf(`#!/bin/sh
if [ "$3" = worktree ] && { [ "$4" = remove ] || [ "$4" = add ]; }; then sleep 16; fi
exec %q "$@"
`, realGit))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// A caller that gives up still ends the command.
	short, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := RemoveWorktree(short, removeRepo, removePath, false); err == nil || short.Err() == nil {
		t.Fatalf("canceled removal = %v", err)
	}
	if _, err := os.Stat(removePath); err != nil {
		t.Fatal("canceled removal deleted the checkout")
	}

	removed := make(chan error, 1)
	go func() { removed <- RemoveWorktree(t.Context(), removeRepo, removePath, false) }()
	if err := RestoreCleanupWorktree(t.Context(), restoreRepo, restorePath, "cleanup-test", head); err != nil {
		t.Errorf("slow restore: %v", err)
	}
	if err := <-removed; err != nil {
		t.Errorf("slow removal: %v", err)
	}
	if _, err := os.Stat(removePath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("removed checkout is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(restorePath, "README.md")); err != nil {
		t.Errorf("checkout was not restored: %v", err)
	}
}
