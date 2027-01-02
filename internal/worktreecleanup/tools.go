package worktreecleanup

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

const (
	// maxListedSessions keeps a busy main checkout from flooding the listing.
	maxListedSessions = 20
	// heldWorkTimeout bounds the checks on this machine before a remote removal.
	heldWorkTimeout = 30 * time.Second
	// remoteRemovalTimeout covers the owner's limits, 30 seconds of checks and
	// two minutes of deleting, and the round trip.
	remoteRemovalTimeout = 3 * time.Minute
)

// worktreeView is one checkout as agents see it.
type worktreeView struct {
	Path string `json:"path"`
	// Branch is empty when HEAD is detached.
	Branch  string `json:"branch"`
	Head    string `json:"head"`
	Main    bool   `json:"main"`
	Locked  bool   `json:"locked"`
	Managed bool   `json:"managed"`
	State   string `json:"state"`
	// SessionCount includes sessions left out of Sessions.
	SessionCount int           `json:"session_count"`
	Sessions     []sessionView `json:"sessions"`
}

type sessionView struct {
	ID       string           `json:"session_id"`
	Platform string           `json:"platform"`
	Title    string           `json:"title"`
	Status   db.SessionStatus `json:"status"`
	Queued   bool             `json:"queued"`
}

type worktreeListResult struct {
	RemoteID  string         `json:"remote_id"`
	Worktrees []worktreeView `json:"worktrees"`
	// SessionsIncomplete means a session using a worktree may be missing.
	SessionsIncomplete bool `json:"sessions_incomplete,omitempty"`
}

type worktreeRemovalResult struct {
	Removed bool `json:"removed"`
	// Path and Branch identify what was removed and what was kept.
	Path    string               `json:"path"`
	Branch  string               `json:"branch,omitempty"`
	Head    string               `json:"head,omitempty"`
	Refusal *git.WorktreeRefusal `json:"refusal,omitempty"`
}

// Tools contributes the worktrees tool.
func (m *Module) Tools() []server.ServerTool {
	if m.d.Store == nil || m.d.Caller == nil {
		return nil
	}
	return []server.ServerTool{{Tool: mcplib.NewTool("worktrees",
		mcplib.WithDescription("List a project's git worktrees on one machine, with their branch, local changes and the sessions using them, and remove one that is clean and unused. Remove a worktree only when the user asked for it. Removal keeps the branch and its commits, cannot be forced, and reports which guard refused it. Use action help for inputs and examples."),
		mcplib.WithDestructiveHintAnnotation(true),
		mcplib.WithOpenWorldHintAnnotation(false),
		mcplib.WithString("action", mcplib.Required(), mcplib.Enum("help", "list", "remove")),
		mcplib.WithString("directory", mcplib.Description("list, remove: absolute directory of the project on the machine named by remote_id.")),
		mcplib.WithString("remote_id", mcplib.Description("list, remove: machine that owns the project; local means this machine. Fails if the machine is not connected.")),
		mcplib.WithString("path", mcplib.Description("remove: absolute path of the worktree, exactly as list returned it."))),
		Handler: m.handleTool}}
}

var toolArguments = map[string][]string{
	"help":   {},
	"list":   {"directory", "remote_id"},
	"remove": {"directory", "remote_id", "path"},
}

func (m *Module) handleTool(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	action, err := req.RequireString("action")
	if err != nil {
		return mcplib.NewToolResultError("action is required"), nil
	}
	names, known := toolArguments[action]
	if !known {
		return mcplib.NewToolResultError("unknown action; use help, list or remove"), nil
	}
	values, problem := stringArguments(req.GetArguments(), names)
	if problem != "" {
		return mcplib.NewToolResultError(problem), nil
	}
	if action == "help" {
		return internalmcp.ToolResultJSON(toolHelp()), nil
	}
	host, ok := m.d.Router().LookupRemote(values["remote_id"])
	if !ok {
		return mcplib.NewToolResultError("machine is unknown or not connected; use the projects tool's machines action to check it, and do not use another machine instead"), nil
	}
	if action == "list" {
		return m.toolList(ctx, host, values["directory"]), nil
	}
	return m.toolRemove(ctx, req, host, values["directory"], values["path"]), nil
}

// stringArguments requires every name and rejects anything else, so an argument
// such as force is never silently ignored.
func stringArguments(args map[string]any, names []string) (map[string]string, string) {
	for name := range args {
		if name != "action" && name != "intent" && !slices.Contains(names, name) {
			return nil, "unknown argument " + name + " for this action; use action help"
		}
	}
	values := map[string]string{}
	for _, name := range names {
		text, ok := args[name].(string)
		if text = strings.TrimSpace(text); !ok || text == "" {
			return nil, name + " is required"
		}
		if name != "remote_id" {
			if !filepath.IsAbs(text) {
				return nil, name + " must be an absolute path"
			}
			text = filepath.Clean(text)
		}
		values[name] = text
	}
	return values, ""
}

func (m *Module) toolList(ctx context.Context, host hostsvc.Host, dir string) *mcplib.CallToolResult {
	entries, err := inspectWorktrees(ctx, host, dir)
	if err != nil {
		return toolFailed(ctx, "list", host, dir, err)
	}
	owner := state.NormalizeRemoteID(host.RemoteID())
	owners, failed := m.inventoryOf(ctx, owner, nil)
	result := worktreeListResult{RemoteID: owner, Worktrees: make([]worktreeView, len(entries)), SessionsIncomplete: len(failed) != 0}
	type listed struct {
		session
		active, queued bool
	}
	rows := make([][]listed, len(entries))
	queued, err := m.d.Store.QueuedMessageCounts(ctx, queueKeys(owners[owner]))
	if err != nil {
		return toolFailed(ctx, "list", host, dir, err)
	}
	for _, s := range owners[owner] {
		if s.SourceChild && settled(s.Session) {
			continue // a finished subagent; its parent is listed
		}
		if i := checkoutOf(entries, s.Directory, owner == state.LocalRemoteID); i >= 0 {
			held := slices.ContainsFunc(queueKeys([]session{s}), func(key state.Key) bool { return queued[key] != 0 })
			rows[i] = append(rows[i], listed{session: s, active: held || !settled(s.Session), queued: held})
		}
	}
	for i, entry := range entries {
		view := worktreeView{Path: entry.Path, Branch: entry.Branch, Head: entry.Head, Main: entry.Main, Locked: entry.Locked,
			Managed: entry.Managed, State: entry.State, SessionCount: len(rows[i]), Sessions: []sessionView{}}
		// Sessions that need the checkout now come first, then the most recent.
		slices.SortStableFunc(rows[i], func(a, b listed) int {
			if a.active != b.active {
				if a.active {
					return -1
				}
				return 1
			}
			return int(min(max(b.TimeUpdated-a.TimeUpdated, -1), 1))
		})
		for _, s := range rows[i][:min(len(rows[i]), maxListedSessions)] {
			status := s.Status
			if needsUser(s.Session) {
				status = db.StatusWaiting
			}
			view.Sessions = append(view.Sessions, sessionView{ID: s.ID, Platform: s.route, Title: s.Title, Status: status, Queued: s.queued})
		}
		result.Worktrees[i] = view
	}
	return internalmcp.ToolResultJSON(result)
}

// queueKeys returns the keys hasQueuedWork reads, to count them all at once.
func queueKeys(sessions []session) []state.Key {
	keys := make([]state.Key, 0, 2*len(sessions))
	for _, s := range sessions {
		keys = append(keys, state.Key{Platform: s.key.Platform, SessionID: s.ID}, state.Key{Platform: s.route, SessionID: s.ID})
	}
	return keys
}

// inspectWorktrees still lists an older owner's checkouts, without their state.
func inspectWorktrees(ctx context.Context, host hostsvc.Host, dir string) ([]hostsvc.WorktreeDetail, error) {
	if guarded, ok := host.(hostsvc.GuardedWorktrees); ok {
		entries, err := guarded.InspectWorktrees(ctx, dir)
		if !errors.Is(err, platforms.ErrUnsupported) {
			return entries, err
		}
	}
	plain, err := host.ListWorktrees(ctx, dir)
	if err != nil {
		return nil, err
	}
	entries := make([]hostsvc.WorktreeDetail, len(plain))
	for i, entry := range plain {
		// An owner this old cannot remove a worktree here, managed or not.
		entries[i] = hostsvc.WorktreeDetail{Worktree: entry, State: git.StateUnknown}
	}
	return entries, nil
}

// checkoutOf finds the innermost checkout containing dir, or -1. Only paths on
// this machine can be resolved.
func checkoutOf(entries []hostsvc.WorktreeDetail, dir string, local bool) int {
	uses := within
	if local {
		uses = usesCheckout
	}
	found := -1
	for i, entry := range entries {
		if uses(entry.Path, dir) && (found < 0 || len(entry.Path) > len(entries[found].Path)) {
			found = i
		}
	}
	return found
}

func (m *Module) toolRemove(ctx context.Context, req mcplib.CallToolRequest, host hostsvc.Host, dir, path string) *mcplib.CallToolResult {
	guarded, ok := host.(hostsvc.GuardedWorktrees)
	if !ok {
		return toolFailed(ctx, "remove", host, path, platforms.ErrUnsupported)
	}
	owner := state.NormalizeRemoteID(host.RemoteID())
	removal := hostsvc.WorktreeRemovalRequest{Dir: dir, Path: path}
	if owner == state.LocalRemoteID {
		// Agents connected here run here, so only a local target can be theirs.
		directory, problem := m.callerDirectory(ctx, req)
		if problem != "" {
			return mcplib.NewToolResultError(problem)
		}
		removal.CallerDirectory = directory
	} else {
		checkCtx, cancelCheck := context.WithTimeout(ctx, heldWorkTimeout)
		defer cancelCheck()
		// This machine holds messages queued for the owner's sessions, which the
		// owner cannot see. The lease keeps new ones out until it has finished.
		users, err := m.usersOf(checkCtx, owner, path, within)
		if err != nil {
			return removalResult(ctx, owner, path, nil, unverified(err, owner, path, "could not verify the sessions using this worktree"))
		}
		known := sessionIDs(users)
		leaseCtx, release, err := m.d.Store.TryWorktreeMaintenance(checkCtx, state.DirectoryScope(owner, path, known...))
		if err != nil {
			return removalResult(ctx, owner, path, nil, unverified(err, owner, path, "other session work did not settle in time"))
		}
		defer release()
		if err := m.verifyHeldWork(leaseCtx, owner, path, known); err != nil {
			return removalResult(ctx, owner, path, nil, unverified(err, owner, path, "could not verify the sessions using this worktree"))
		}
		remoteCtx, cancel := context.WithTimeout(ctx, remoteRemovalTimeout)
		defer cancel()
		ctx = remoteCtx
	}
	removed, err := guarded.RemoveGuardedWorktree(ctx, removal)
	if err != nil {
		var refusal *git.WorktreeRefusal
		if !errors.As(err, &refusal) {
			return toolFailed(ctx, "remove", host, path, err)
		}
	}
	if owner != state.LocalRemoteID && removed != nil && removed.Removed {
		// The owner now holds the receipt that matches this removal. One left
		// here by an earlier cleanup attempt would restore an outdated commit.
		if err := m.forget(context.WithoutCancel(ctx), owner, path); err != nil {
			removalLog(owner, path).WithError(err).Warn("worktrees tool: dropping an outdated receipt failed")
		}
	}
	return removalResult(ctx, owner, path, removed, err)
}

// verifyHeldWork checks what this machine knows about a remote owner's sessions.
// The owner repeats every check it can make itself.
func (m *Module) verifyHeldWork(ctx context.Context, owner, path string, known []string) error {
	users, err := m.usersOf(ctx, owner, path, within)
	if err != nil {
		return err
	}
	if err := refuseNewUsers(users, known); err != nil {
		return err
	}
	for _, s := range users {
		if err := refuseUnsettled(s.Session); err != nil {
			return err
		}
		if queued, err := m.hasQueuedWork(ctx, s); err != nil {
			return err
		} else if queued {
			return refuseSession(s.ID, git.GuardSessionQueued, "session has queued work")
		}
	}
	return nil
}

// callerDirectory finds the calling session's checkout. An unknown caller could
// be working in the very worktree it asks to remove, so it is refused.
func (m *Module) callerDirectory(ctx context.Context, req mcplib.CallToolRequest) (string, string) {
	caller, err := internalmcp.SessionCallerFromRequest(req)
	if err != nil {
		return "", err.Error()
	}
	if caller == nil {
		return "", "the calling session is unknown, so ocman cannot tell whether it works in this worktree; ask the user to remove it from the dashboard's Worktrees view"
	}
	row, err := m.d.Caller(ctx, caller.Kind, caller.SessionID)
	if internalmcp.CallerPending(err) {
		return "", internalmcp.ErrCallerPending.Error()
	}
	if err != nil || row == nil || row.Directory == "" {
		log.WithContext(ctx).WithError(err).WithFields(log.Fields{"caller_platform": caller.Kind, "caller_session_id": caller.SessionID}).Warn("worktrees tool: caller could not be resolved")
		return "", internalmcp.ErrCallerUnverified.Error()
	}
	return row.Directory, ""
}

func removalResult(ctx context.Context, owner, path string, removal *hostsvc.WorktreeRemoval, err error) *mcplib.CallToolResult {
	result := worktreeRemovalResult{Path: path}
	if removal != nil {
		result.Removed, result.Branch, result.Head, result.Refusal = removal.Removed, removal.Branch, removal.Head, removal.Refusal
	}
	errors.As(err, &result.Refusal)
	entry := log.WithContext(ctx).WithFields(log.Fields{"component": "worktreecleanup", "remote_id": owner, "worktree_path": path, "removed": result.Removed})
	if result.Refusal != nil {
		result.Removed = false
		entry = entry.WithField("guard", result.Refusal.Guard)
	}
	entry.Info("worktrees tool: remove")
	out := internalmcp.ToolResultJSON(result)
	out.IsError = !result.Removed
	return out
}

func toolFailed(ctx context.Context, action string, host hostsvc.Host, path string, err error) *mcplib.CallToolResult {
	switch {
	case errors.Is(err, git.ErrNotARepo):
		return mcplib.NewToolResultError("directory is not a git repository on that machine")
	case errors.Is(err, platforms.ErrRemoteOffline):
		return mcplib.NewToolResultError("machine is not connected; do not use another machine instead")
	case errors.Is(err, platforms.ErrUnsupported):
		return mcplib.NewToolResultError("that machine cannot enforce the removal guards, so nothing was removed; ocman must be updated there first")
	}
	removalLog(host.RemoteID(), path).WithContext(ctx).WithError(err).WithField("action", action).Error("worktrees tool failed")
	if action == "remove" {
		return mcplib.NewToolResultError("removal was not confirmed, so the worktree may be gone, intact or partly deleted: " + err.Error() + "; list the worktrees to see the current state")
	}
	return mcplib.NewToolResultError("could not list worktrees; retry later")
}

func toolHelp() map[string]any {
	return map[string]any{
		"actions": []string{"help", "list", "remove"},
		"help":    map[string]any{"action": "Describes the actions, inputs, guards and outputs.", "example": `{"action":"help"}`},
		"list": map[string]any{
			"action":        "Lists the project's worktrees on one machine, main checkout first, with the sessions using each. Read-only.",
			"required":      toolArguments["list"],
			"example":       `{"action":"list","directory":"/absolute/project/path","remote_id":"local"}`,
			"output_schema": "{remote_id, worktrees: [{path, branch, head, main, locked, managed, state, session_count, sessions: [{session_id, platform, title, status, queued}]}], sessions_incomplete}",
		},
		"remove": map[string]any{
			"action":        "Removes one worktree directory. Its branch and commits stay, and an idle session that used it gets the directory back on its next message while that branch still exists at the same commit. Not when HEAD was detached.",
			"required":      toolArguments["remove"],
			"example":       `{"action":"remove","directory":"/absolute/project/path","remote_id":"local","path":"/absolute/.worktrees/project/session-1"}`,
			"output_schema": "{removed, path, branch, head, refusal: {guard, reason, session_id}}",
		},
		"rules": []string{
			"remove a worktree only when the user asked for it; never tidy up on your own initiative, and never remove one because it looks unused",
			"there is no force option; when a guard refuses, report it to the user instead of deleting files, stopping sessions or running git yourself to get around it",
			"deleting or moving the branch afterwards blocks the sessions that used the worktree, because it can no longer be restored",
			"take directory and remote_id from the projects tool and path from list; a directory exists only on its own machine",
			"state is clean, dirty (modified or untracked files) or unknown; ignored files are not reported and removal deletes them; branch is empty when HEAD is detached",
			"sessions lists up to 20 per worktree, active ones first; session_count is the total. Finished subagents are left out. sessions_incomplete means some could not be read",
		},
		"guards": map[string]string{
			git.GuardMainCheckout:    "It is the project's main checkout.",
			git.GuardNotWorktree:     "The path is not a worktree of this project.",
			git.GuardUnmanaged:       "It is outside the .worktrees directory ocman manages for the project.",
			git.GuardMissing:         "The directory is missing or a symlink.",
			git.GuardLocked:          "The worktree is locked in git.",
			git.GuardDirty:           "It has modified or untracked files, or index flags that can hide them.",
			git.GuardSubmodules:      "It contains submodules.",
			git.GuardGitOperation:    "A merge, rebase or other git operation is unfinished, or HEAD moved during the check.",
			git.GuardDetachedCommits: "HEAD is detached at commits that no local or remote-tracking branch contains.",
			git.GuardCallerCheckout:  "You work in it.",
			git.GuardSessionBusy:     "A session using it is active or has background work.",
			git.GuardSessionWaiting:  "A session using it waits on the user.",
			git.GuardSessionQueued:   "A session using it has queued messages.",
			git.GuardSessionExternal: "A session using it runs outside ocman.",
			git.GuardTerminal:        "A terminal is open in it, or terminals could not be checked.",
			git.GuardUnverified:      "The sessions using it could not be checked or could not be resumed afterwards; the reason says why.",
		},
		"errors": []string{"action is required", "unknown action", "missing, unknown or relative argument", "machine is unknown or not connected", "machine cannot enforce the guards", "directory is not a git repository", "the calling session is unknown"},
	}
}
