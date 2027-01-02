// Package gitexec centralises construction of `git` subprocesses with a
// hardened environment. Every git invocation in ocman must go through
// this package so that three safety properties hold uniformly:
//
//  1. Git context variables (GIT_DIR, GIT_INDEX_FILE, …) are stripped.
//     Without this, ocman commands run from inside a git hook (e.g.
//     pre-commit, which exports GIT_DIR / GIT_INDEX_FILE) would be
//     redirected into the wrong repository.
//
//  2. GIT_TERMINAL_PROMPT=0 and GIT_OPTIONAL_LOCKS=0 are set, so git
//     never blocks on a credential prompt and never takes optional
//     index locks while we only read repository state.
//
//  3. At most eight git subprocesses run at once, preventing concurrent
//     project polling from starving latency-sensitive request handling.
//
//  4. Every subprocess runs under a deadline: the caller's own when it has
//     one, otherwise DefaultCommandTimeout, so wedged git cannot hold a
//     fork slot forever. Captured-output drain after exit or cancellation
//     is bounded the same way, by DefaultWaitDelay.
//
// Callers pass the repository selector (`-C <dir>`) themselves, matching
// git's own CLI shape; Output is a convenience for the common
// "run and return trimmed stdout" case.
package gitexec

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ocman/ocman/internal/srvtiming"
)

// DefaultCommandTimeout bounds every git subprocess whose caller context has
// no deadline of its own. A wedged git (credential prompt, hung filesystem,
// oversized fetch) must not occupy one of the fork slots indefinitely.
// Callers with legitimately longer work — clone, fetch, big worktree add —
// must pass a context with an explicit, longer deadline.
const DefaultCommandTimeout = 60 * time.Second

// defaultCommandTimeout is DefaultCommandTimeout in a var so tests can
// shorten the budget instead of waiting out the real one.
var defaultCommandTimeout = DefaultCommandTimeout

// DefaultWaitDelay bounds waiting for captured output to drain after git
// exits or is killed. A transport helper that outlives git can otherwise
// keep the inherited pipes open, blocking the command call and pinning its
// fork slot past the deadline. Network callers needing a tighter bound
// override it with WithWaitDelay.
const DefaultWaitDelay = 5 * time.Second

// defaultWaitDelay is DefaultWaitDelay in a var so tests can shorten the
// drain bound instead of waiting out the real one.
var defaultWaitDelay = DefaultWaitDelay

const maxConcurrentProcesses = 8

var processSlots = make(chan struct{}, maxConcurrentProcesses)

// contextVars lists environment variables that override git's
// repository location or configuration file. They are stripped so a
// caller running inside a git hook can't redirect our commands into the
// wrong repository.
var contextVars = map[string]bool{
	"GIT_DIR":                          true,
	"GIT_CONFIG":                       true,
	"GIT_INDEX_FILE":                   true,
	"GIT_WORK_TREE":                    true,
	"GIT_OBJECT_DIRECTORY":             true,
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
	"GIT_COMMON_DIR":                   true,
	"GIT_CEILING_DIRECTORIES":          true,
}

// CleanEnv returns os.Environ() with git context variables (GIT_DIR,
// GIT_INDEX_FILE, …) removed. It does NOT append the prompt/locks
// safeguards — use it when you need a clean base environment to extend,
// e.g. test helpers that set GIT_AUTHOR_* identities. Production code
// should prefer Command / Output, which apply the full hardening.
func CleanEnv() []string {
	src := os.Environ()
	out := make([]string, 0, len(src))
	for _, e := range src {
		key := e
		if idx := strings.IndexByte(e, '='); idx >= 0 {
			key = e[:idx]
		}
		if contextVars[key] {
			continue
		}
		out = append(out, e)
	}
	return out
}

// env returns CleanEnv() with the terminal-prompt / optional-locks
// safeguards appended.
func env() []string {
	return append(CleanEnv(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
}

// Cmd is a git subprocess whose execution shares the process-wide fork cap.
type Cmd struct {
	ctx      context.Context
	cmd      *exec.Cmd
	canceled atomic.Bool
	// cancel releases the default deadline derived in Command, if any.
	cancel context.CancelFunc
}

// Command constructs a `git <args...>` command with the hardened
// environment. Callers supply the repository selector (typically
// `-C <dir>`) and may invoke Output, CombinedOutput, or Run as needed.
// A context without a deadline gets DefaultCommandTimeout; longer work
// needs an explicit, longer deadline from the caller.
func Command(ctx context.Context, args ...string) *Cmd {
	var cancel context.CancelFunc
	if _, ok := ctx.Deadline(); !ok {
		ctx, cancel = context.WithTimeout(ctx, defaultCommandTimeout)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.WaitDelay = defaultWaitDelay
	cmd.Env = env()
	if len(args) >= 2 && args[0] == "-C" {
		if root := checkoutRoot(args[1]); root != "" {
			// An explicit work tree overrides core.bare even during discovery.
			cmd.Env = append(cmd.Env, "GIT_WORK_TREE="+root)
		}
	}
	c := &Cmd{ctx: ctx, cmd: cmd, cancel: cancel}
	kill := cmd.Cancel
	cmd.Cancel = func() error {
		err := kill()
		if err == nil {
			c.canceled.Store(true)
		}
		return err
	}
	return c
}

// stop releases the default-deadline timer once the command has finished.
// Callers defer it so commandError still sees the pre-cancel context.
func (c *Cmd) stop() {
	if c.cancel != nil {
		c.cancel()
	}
}

func checkoutRoot(dir string) string {
	root, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return ""
	}
	for {
		if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
			return root
		}
		// Stop at a bare repository rather than adopting an enclosing checkout.
		if _, err := os.Stat(filepath.Join(root, "HEAD")); err == nil {
			if objects, err := os.Stat(filepath.Join(root, "objects")); err == nil && objects.IsDir() {
				return ""
			}
		}
		parent := filepath.Dir(root)
		if parent == root {
			return ""
		}
		root = parent
	}
}

func (c *Cmd) Output() ([]byte, error) {
	defer c.stop()
	out, err := withSlot(c.ctx, c.cmd.Output)
	return out, c.commandError(err)
}

// Keep the process error as evidence, but retain the context cause when our
// cancellation hook actually killed it. A signal or a canceled caller alone
// must not relabel an unrelated process failure as harmless cancellation.
func (c *Cmd) commandError(err error) error {
	if err != nil && c.canceled.Load() && c.ctx.Err() != nil {
		return errors.Join(err, c.ctx.Err())
	}
	return err
}

// WithEnv adds operation-specific environment overrides after the hardened defaults.
func (c *Cmd) WithEnv(entries ...string) *Cmd {
	c.cmd.Env = append(c.cmd.Env, entries...)
	return c
}

// WithWaitDelay overrides DefaultWaitDelay for inherited output pipes after
// cancellation or process exit. Network callers use it when transport
// helpers may outlive git.
func (c *Cmd) WithWaitDelay(delay time.Duration) *Cmd {
	c.cmd.WaitDelay = delay
	return c
}

func (c *Cmd) CombinedOutput() ([]byte, error) {
	defer c.stop()
	out, err := withSlot(c.ctx, c.cmd.CombinedOutput)
	return out, c.commandError(err)
}

func (c *Cmd) Run() error {
	defer c.stop()
	_, err := withSlot(c.ctx, func() (struct{}, error) {
		return struct{}{}, c.cmd.Run()
	})
	return c.commandError(err)
}

// ErrStopStream, returned by a Stream reader, ends the command early
// without error: the process is killed and its exit status ignored.
var ErrStopStream = errors.New("stop stream")

// Stream runs the command and hands its stdout to read, so a caller can
// stop on a budget instead of buffering the whole output.
func (c *Cmd) Stream(read func(io.Reader) error) error {
	defer c.stop()
	_, err := withSlot(c.ctx, func() (struct{}, error) {
		out, err := c.cmd.StdoutPipe()
		if err != nil {
			return struct{}{}, err
		}
		if err := c.cmd.Start(); err != nil {
			return struct{}{}, err
		}
		rerr := read(out)
		if rerr != nil {
			// Kill so Wait cannot block on a writer stuck on a full pipe.
			_ = c.cmd.Process.Kill()
			_ = c.cmd.Wait()
			if errors.Is(rerr, ErrStopStream) {
				return struct{}{}, nil
			}
			return struct{}{}, rerr
		}
		return struct{}{}, c.cmd.Wait()
	})
	return c.commandError(err)
}

func withSlot[T any](ctx context.Context, run func() (T, error)) (T, error) {
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	select {
	case processSlots <- struct{}{}:
	default:
		wait := srvtiming.Begin(ctx, "git_slot_wait")
		select {
		case processSlots <- struct{}{}:
			wait.End()
		case <-ctx.Done():
			wait.End()
			var zero T
			return zero, ctx.Err()
		}
	}
	defer func() { <-processSlots }()
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	return run()
}

// Output runs `git -C <dir> <args...>` and returns trimmed stdout.
// stderr is discarded; failure is signalled by a non-nil error.
func Output(ctx context.Context, dir string, args ...string) (string, error) {
	full := append([]string{"-C", dir}, args...)
	out, err := Command(ctx, full...).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
