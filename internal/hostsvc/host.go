// Package hostsvc defines the directory/host-scoped adapter seam — the
// directory analogue of internal/platforms. Where Platform owns
// session-scoped operations resolved by Registry.PlatformForSession,
// Host owns directory-scoped operations (git, worktree, tmux, projects)
// resolved by Router.ForDir / Router.LookupRemote.
//
// The rule that keeps remote support from becoming a tax on every
// future feature: every operation that touches a machine's filesystem,
// processes, git working tree, or agent runtime is expressed as a method
// on an owner-resolved Host, never as a direct call to a package-level
// local helper from an HTTP handler. The local Host (internal/hostsvc/
// local) is the only place that imports the git package/tmux;
// a gRPC-backed Host (internal/remote) proxies the same methods to the
// owning remote, which executes its own local Host.
//
// See spec/multi-remote-support/architecture.md AD-16.
package hostsvc

import (
	"context"
	"io"
	"net/url"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
)

// HostCaps reports which directory-scoped capabilities a host supports.
// Surfaced via /api/capabilities so the frontend can gate host-touching
// UI on flags rather than on remote identity (R-B). v1 local and remote
// OpenCode hosts report all true.
type HostCaps struct {
	GitDiff   bool `json:"gitDiff"`
	Worktrees bool `json:"worktrees"`
	Tmux      bool `json:"tmux"`
	Projects  bool `json:"projects"`
	// SessionLaunch reports whether the host can launch a managed agent
	// runtime for a new session (a platform's runtime is usable).
	// Distinct from Tmux: a future container runtime can launch without
	// tmux, and the tmux binary can be present without the agent CLI on
	// PATH (#390 / AD-8). Older hosts send it as "opencodeLaunch"; see
	// UnmarshalJSON and LegacyHostCaps.
	SessionLaunch bool `json:"sessionLaunch"`
	// The settings below exist only while a platform providing them is
	// enabled on the host (today OpenCode, FR-1). They are named by
	// feature so the frontend never checks platform identity.
	//
	// JudgeModel: the auto-approve reviewer model is selectable.
	JudgeModel bool `json:"judgeModel"`
	// McpConfig: ocman can register itself in the agent's MCP config.
	McpConfig bool `json:"mcpConfig"`
}

// TermWindow is one in-app terminal window with a display title. Mirrors
// the JSON shape the /api/term/windows handler returns.
type TermWindow struct {
	Name  string `json:"name"`
	Title string `json:"title"`
}

// TermAttachRequest selects the terminal window to attach a PTY to.
type TermAttachRequest struct {
	Dir      string
	Window   string
	Readonly bool
}

// TermSize is a terminal resize request in character cells.
type TermSize struct {
	Cols uint16
	Rows uint16
}

// TermFrame is a single viewer->PTY frame. Exactly one of Data / Resize
// is set: Data carries raw keystrokes, Resize a window resize.
type TermFrame struct {
	Data   []byte
	Resize *TermSize
}

// TermConn is the browser side of a terminal attach: the Host reads the
// viewer's frames (keystrokes + resizes) from it and writes PTY output
// back. It is the transport-agnostic seam so the local Host (direct PTY)
// and the remote Host (gRPC-tunnelled PTY) share one Attach signature.
//
// Recv returns the next viewer frame, blocking until one is available or
// the connection closes (io.EOF). Write delivers PTY output to the
// viewer. Close tears the connection down from either side.
type TermConn interface {
	Recv() (TermFrame, error)
	Write(p []byte) error
	Close() error
}

// GitDiffOptions controls a GitDiff call.
type GitDiffOptions struct {
	Force bool
}

// ProjectUpstreams is owner-local repository identity and forge remote data.
type ProjectUpstreams struct {
	CloneURL string         `json:"cloneUrl,omitempty"`
	RepoRoot string         `json:"repoRoot"`
	Remotes  []forge.Remote `json:"remotes"`
	// Identity is the origin's credential-free project identity key
	// (remote.NormalizeUpstream), computed on the owner before URL
	// redaction; "" when there is no origin.
	Identity     string   `json:"identity,omitempty"`
	UpstreamKeys []string `json:"upstreamKeys,omitempty"`
}

// FetchPRHeadRequest identifies a cross-fork PR head to fetch on the owner.
type FetchPRHeadRequest struct {
	RepoRoot string `json:"repoRoot"`
	Remote   string `json:"remote"`
	Number   int    `json:"number"`
}

// WorktreeSessionRequest captures a create-worktree-and-launch action.
type WorktreeSessionRequest struct {
	Creation *platforms.CreationIdentity `json:"creation,omitempty"`
	// InheritModel overrides Creation.Model only if available in the new checkout.
	InheritModel     string `json:"inheritModel,omitempty"`
	Platform         string
	ProjectDir       string
	AutoName         bool
	Prompt           string
	Branch           string
	Title            string
	NewBranch        bool
	BaseRef          string
	MustCreateBranch bool
	PermissionRules  []platforms.PermissionRule
}

// WorktreeSessionResult is the outcome of CreateWorktreeSession: the
// created in-app session (SessionID, the primary output) plus the
// worktree it is rooted at. Worktree sessions run in-app on the
// project's single opencode instance (#265); there is no per-worktree
// tmux process to report.
type WorktreeSessionResult struct {
	// SessionID is the OpenCode session created in-app on the project's
	// single opencode instance, rooted at WorktreePath.
	SessionID     string `json:"sessionId"`
	WorktreePath  string `json:"worktreePath"`
	Branch        string `json:"branch"`
	Reused        bool   `json:"reused"`
	BranchExisted bool   `json:"branchExisted"`
	// Older owners omit this flag and create with the original model selection.
	InheritedModelApplied bool `json:"inheritedModelApplied,omitempty"`
}

// RemoveWorktreeRequest captures a remove-worktree action. Dir is any
// path inside the repo (used to resolve the repo root); Path is the
// worktree to remove.
type RemoveWorktreeRequest struct {
	Dir   string
	Path  string
	Force bool
}

// EnsureProjectOpencodeRequest asks the owning host to guarantee exactly
// one running opencode instance for the project containing ProjectDir
// (any path inside the repo).
type EnsureProjectOpencodeRequest struct {
	ProjectDir string `json:"projectDir"`
}

// EnsureRuntimeResult reports a reachable runtime instance for a
// project: the full Endpoint URL, the resolved repo root, the opaque
// runtime Instance (its ID is the tmux session name for the native
// runtime, kept for observability), and whether this call launched it.
// The managed path is runtime-neutral: callers use Endpoint (or the
// Port() accessor) and never depend on lsof discovery (#390 / AD-2).
type EnsureRuntimeResult struct {
	Endpoint string             `json:"endpoint"`
	RepoRoot string             `json:"repoRoot"`
	Runtime  ocruntime.Instance `json:"runtime"`
	Launched bool               `json:"launched"`
}

// RuntimeEnsurer is implemented by adapters that host a non-OpenCode runtime.
type RuntimeEnsurer interface {
	EnsureRuntime(context.Context, string) (*EnsureRuntimeResult, error)
}

// RuntimeAvailability separates launch prerequisites from transcript browsing.
// Adapters without native prerequisites may omit it.
type RuntimeAvailability interface {
	RuntimeAvailable() bool
}

// WorktreeNamer is implemented by adapters that name automatic worktrees
// without OpenCode: it titles prompt, run in dir, as a branch slug.
type WorktreeNamer interface {
	WorktreeName(ctx context.Context, dir, prompt string) (string, error)
}

// ManagedOpencode identifies a project with a managed OpenCode instance.
type ManagedOpencode struct {
	RepoRoot string `json:"repoRoot"`
	// Machine marks the OpenCode v2 server that serves every project on
	// the host; RepoRoot is then only its working directory.
	Machine bool `json:"machine,omitempty"`
}

// Port returns the TCP port from the instance Endpoint, or "" when the
// endpoint is missing or unparseable. Provided for callers that still
// thread a raw port (e.g. CreateSession) rather than a full URL.
func (r EnsureRuntimeResult) Port() string {
	if r.Endpoint == "" {
		return ""
	}
	u, err := url.Parse(r.Endpoint)
	if err != nil {
		return ""
	}
	return u.Port()
}

// TmuxSession is one tmux session reported by TmuxSessions.
type TmuxSession struct {
	Name     string `json:"name"`
	Path     string `json:"path,omitempty"`
	Attached bool   `json:"attached,omitempty"`
}

// Host is the contract for directory-scoped host operations. The owner
// of a path (local machine or a remote) implements it; handlers resolve
// the owner via Router and delegate.
//
// All methods take an absolute directory on the owning host. Errors are
// returned verbatim; handlers translate sentinel errors (git.ErrNotRepo,
// git.ErrNotARepo, ...) into HTTP status codes as before.
type Host interface {
	ProjectCloner
	// CreateOneOffDirectory allocates a private temporary workspace on this owner.
	CreateOneOffDirectory(context.Context) (string, error)
	// RemoteID returns "local" for the in-process host, else the
	// remote's instance ID. Display/routing only.
	RemoteID() string

	// Capabilities reports which host operations are available.
	Capabilities() HostCaps

	// Doctor reports the host's prerequisite checks (tools on PATH,
	// writable state dir, ...). A remote host may return none.
	Doctor(ctx context.Context) []DoctorCheck

	// GitInfo returns per-directory git status for each dir.
	GitInfo(ctx context.Context, dirs []string) (map[string]git.Info, error)

	// GitDiff returns the working-tree diff for dir.
	GitDiff(ctx context.Context, dir string, opts GitDiffOptions) (*git.Diff, error)

	// GitBranches returns the local branch names for the repo
	// containing dir, current branch first.
	GitBranches(ctx context.Context, dir string) ([]string, error)

	// ListRepoFiles lists the non-ignored files of the repo containing dir,
	// relative to its root; ignored files are appended when ignored is set.
	ListRepoFiles(ctx context.Context, dir string, ignored bool) (*git.FileList, error)

	// ReadRepoFile reads one listed file of the repo containing dir.
	// Returns git.ErrFileNotFound for anything ListRepoFiles would not show.
	ReadRepoFile(ctx context.Context, dir, path string, ignored bool) (*git.FileContent, error)

	// SaveComposerAttachment stores streamed bytes in the owning host's cache.
	SaveComposerAttachment(ctx context.Context, req ComposerAttachmentRequest, reader io.Reader) (*ComposerAttachment, error)

	// GitCheckout switches the working tree in dir to branch. Returns
	// git.ErrDirtyCheckout when git refuses due to local changes.
	GitCheckout(ctx context.Context, dir, branch string) error

	// ProjectUpstreams resolves the repository root and parses forge remote
	// candidates using the owning machine's git configuration. The hub decides
	// which hosts it supports.
	ProjectUpstreams(ctx context.Context, dir string) (*ProjectUpstreams, error)

	// FetchPRHead fetches a cross-fork PR head into the owner's repository.
	FetchPRHead(ctx context.Context, req FetchPRHeadRequest) (string, error)

	// ListWorktrees returns parsed `git worktree list` for the repo
	// containing dir.
	ListWorktrees(ctx context.Context, dir string) ([]git.Worktree, error)

	// WorktreeDefaultBaseRef returns the resolver's best-guess base ref
	// for new worktrees in the repo containing dir.
	WorktreeDefaultBaseRef(ctx context.Context, dir string) (string, error)

	// CreateWorktreeSession creates (or reuses) a worktree, ensures the
	// project's single opencode instance is running, and creates an
	// in-app session rooted at the worktree on that instance. Returns
	// the created session ID (#268). Runs on the owning host (R-C).
	CreateWorktreeSession(ctx context.Context, req WorktreeSessionRequest) (*WorktreeSessionResult, error)

	// RemoveWorktree removes the worktree at path from the repo
	// containing dir. With force, discards uncommitted changes. Runs on
	// the owning host (R-C).
	RemoveWorktree(ctx context.Context, req RemoveWorktreeRequest) error

	// EnsureRuntime guarantees a reachable runtime for the owner-local
	// platform and directory. OpenCode keeps its singleflight project/machine
	// lifecycle. Non-TCP providers return an endpoint without a port.
	EnsureRuntime(ctx context.Context, platform, dir string) (*EnsureRuntimeResult, error)

	// StopProjectOpencode stops and forgets the project's tracked managed
	// instance. It is a no-op when no instance is tracked.
	StopProjectOpencode(ctx context.Context, req EnsureProjectOpencodeRequest) error

	// RestartProjectOpencode stops the project's currently tracked managed
	// instance (if any) and then re-ensures it, launching a fresh one.
	// Runs under the same singleflight key as EnsureProjectOpencode so a
	// restart cannot race an ensure. A Stop failure is soft (logged, then
	// the relaunch proceeds). Returns the fresh result with Launched=true.
	// Owner-routed via Router.ForDir exactly like EnsureProjectOpencode, so
	// it works for local and remote native instances (AD-7).
	RestartProjectOpencode(ctx context.Context, req EnsureProjectOpencodeRequest) (*EnsureRuntimeResult, error)
	// ReloadOpencode refreshes the existing v2 machine server without restarting it.
	// Running turns continue; pending permissions and questions are cancelled.
	ReloadOpencode(ctx context.Context) error

	// ManagedOpencodes lists every project with a managed OpenCode instance.
	ManagedOpencodes(ctx context.Context) ([]ManagedOpencode, error)

	// TmuxSessions lists the host's tmux sessions.
	TmuxSessions(ctx context.Context) ([]TmuxSession, error)

	// Projects returns the host's known projects (its projects index).
	Projects(ctx context.Context) ([]db.ProjectStats, error)

	// TermWindows lists the in-app terminal windows for dir.
	TermWindows(ctx context.Context, dir string) ([]TermWindow, error)

	// TermCreateWindow creates a new terminal window for dir and returns
	// its name.
	TermCreateWindow(ctx context.Context, dir string) (string, error)

	// TermKillWindow kills the terminal window belonging to dir.
	TermKillWindow(ctx context.Context, dir, window string) error

	// TermAttach attaches an interactive PTY (on the owning host) to the
	// window selected by req and bridges it to conn until either side
	// closes. Runs on the owner (R-C): a remote terminal opens a shell on
	// the remote machine, not the hub.
	TermAttach(ctx context.Context, req TermAttachRequest, conn TermConn) error
}

// DoctorCheck is one prerequisite check in the /api/doctor report.
type DoctorCheck struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Required bool   `json:"required"`
	OK       bool   `json:"ok"`
	Detail   string `json:"detail"`
	Hint     string `json:"hint"`
	// Pending is set while the result may still change by itself.
	Pending bool `json:"pending,omitempty"`
}
