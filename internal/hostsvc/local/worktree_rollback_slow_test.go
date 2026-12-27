package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/testutil"
)

// rollbackTimeout limits the wait for other sessions' work, not the removal.
func TestWorktreeRollbackFinishesASlowRemoval(t *testing.T) {
	repo := initRepo(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	testutil.WriteScript(t, filepath.Join(bin, "git"), fmt.Sprintf(`#!/bin/sh
if [ "$3" = worktree ] && [ "$4" = remove ]; then sleep %d; fi
exec %q "$@"
`, int(rollbackTimeout.Seconds())+1, realGit))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	h := New(Deps{Runtime: &fakeRuntime{endpoint: "http://127.0.0.1:4242"},
		CreatePlatformSession: func(context.Context, string, platforms.CreateSessionRequest, []platforms.PermissionRule) (*platforms.CreateSessionResponse, error) {
			return nil, errors.New("creation failed")
		}})
	if _, err := h.CreateWorktreeSession(t.Context(), hostsvc.WorktreeSessionRequest{ProjectDir: repo, Branch: "feature", NewBranch: true}); err == nil {
		t.Fatal("creation succeeded")
	}
	if isDir(git.WorktreePathFor(repo, "feature")) || hasBranch(repo, "feature") {
		t.Fatal("slow rollback left the failed launch's checkout behind")
	}
}
