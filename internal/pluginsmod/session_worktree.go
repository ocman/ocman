package pluginsmod

import (
	"context"
	"errors"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

// createWorktreeSession starts a run on a branch of its approved project. This
// machine's host owns the checkout's path, reuse and rollback.
func (m *Module) createWorktreeSession(ctx context.Context, platform, project, title string, worktree *plugins.SessionWorktree, identity *platforms.CreationIdentity, rules []platforms.PermissionRule) (string, error) {
	created, err := m.deps.Local().CreateWorktreeSession(ctx, hostsvc.WorktreeSessionRequest{
		Platform: platform, ProjectDir: project, Title: title, Creation: identity, PermissionRules: rules,
		Branch: worktree.Branch, BaseRef: worktree.BaseRef, NewBranch: true, MustCreateBranch: worktree.MustCreate,
	})
	if errors.Is(err, git.ErrBranchAlreadyExists) || errors.Is(err, git.ErrBranchCheckedOutElsewhere) || errors.Is(err, git.ErrPathConflict) {
		return "", &plugins.WireError{Category: plugins.ErrorConflict}
	}
	if err != nil {
		return "", err
	}
	return created.SessionID, nil
}

func pluginSessionRules(rules []plugins.SessionPermissionRule) []platforms.PermissionRule {
	pinned := make([]platforms.PermissionRule, len(rules))
	for i, rule := range rules {
		pinned[i] = platforms.PermissionRule{Permission: rule.Permission, Pattern: rule.Pattern, Action: rule.Action}
	}
	return pinned
}
