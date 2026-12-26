// Package ocruntime abstracts how a project's OpenCode instance is
// hosted. The Runtime interface is the plug point for alternative
// hosting strategies (a container runtime lands in epic #375); the
// native-tmux implementation here reproduces ocman's existing behaviour:
// one opencode process per project in a tmux session, reachable over
// loopback HTTP.
package ocruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/ocman/ocman/internal/platforms/opencode/api"
)

// LaunchSpec describes a requested OpenCode instance. The port is
// allocated by the host (AD-3: allocation is host policy) and threaded
// through so the runtime launches on a known endpoint instead of
// letting opencode pick one.
type LaunchSpec struct {
	RepoRoot string // working directory the instance is rooted at
	Host     string // host to bind/reach (e.g. "127.0.0.1")
	Port     int    // ocman-allocated port
	// Starting, if set, is called once preparation is done, right before a
	// process can start. A Launch that failed without calling it started none.
	Starting func()
}

// Instance is a launched OpenCode instance.
type Instance struct {
	Endpoint string // full base URL, e.g. "http://127.0.0.1:41235"
	Kind     string // runtime kind, e.g. "native-tmux"
	ID       string // runtime-specific handle (tmux session name here)
	PID      int    // process id when known (0 for tmux — the pane owns it)
	// RepoRoot is the project this endpoint is expected to serve. Probe
	// checks the live instance against it so a recycled port answering
	// from a different project reads as unreachable. Empty disables the
	// check (adopted instances we did not launch).
	RepoRoot string
}

var ErrProbeUnreachable = errors.New("OpenCode instance is unreachable")

// ErrProbeNotReady means the API answered but cannot currently serve requests.
var ErrProbeNotReady = errors.New("OpenCode instance is temporarily unavailable")

// ErrProbeIdentityMismatch positively rejects the server answering this endpoint.
var ErrProbeIdentityMismatch = errors.New("OpenCode endpoint identity does not match")

// Runtime hosts a project's OpenCode instance.
type Runtime interface {
	// Launch starts an instance for spec and returns its handle. The
	// caller-allocated spec.Port is threaded to the process.
	Launch(ctx context.Context, spec LaunchSpec) (*Instance, error)
	// Probe returns nil when the instance is serving, ErrAuthentication
	// for a credential mismatch, ErrProbeNotReady for temporary API failures,
	// or ErrProbeUnreachable otherwise. Transport errors preserve their cause.
	Probe(ctx context.Context, inst *Instance) error
	// Stop returns nil only when the instance is stopped or known absent.
	// An error must not be treated as confirmation that active turns ended.
	Stop(ctx context.Context, inst *Instance) error
}

// AllocateLoopbackPort returns a free TCP port on the loopback
// interface by binding to :0 and closing immediately. There is an
// inherent TOCTOU window (another process could grab the port before
// the caller binds it) — acceptable here because opencode retries and
// this matches the standard free-port idiom.
//
// ponytail: bind→close is the standard trick; add a retry loop only if
// the race ever bites in practice.
func AllocateLoopbackPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("allocate loopback port: %w", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// probeConfig reports whether GET {endpoint}/config answers 200. It is
// the shared Probe implementation, split out so tests can drive it
// against an httptest server. A non-200, a refused connection, or any
// transport error is classified as unreachable; 401/403 is authentication.
func probeConfig(ctx context.Context, client *http.Client, endpoint string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/config", nil)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrProbeUnreachable, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ocapi.ErrAuthentication) {
			return err
		}
		return fmt.Errorf("%w: %w", ErrProbeUnreachable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			return fmt.Errorf("%w: %w: upstream HTTP %d", ErrProbeUnreachable, ErrProbeNotReady, resp.StatusCode)
		}
		return fmt.Errorf("%w: upstream HTTP %d", ErrProbeUnreachable, resp.StatusCode)
	}
	return nil
}

// probeIdentity reports whether the instance answering endpoint is
// rooted at repoRoot. Loopback ports are OS-ephemeral and get recycled:
// after a project's opencode dies another project can be handed the same
// port, and a /config 200 from that stranger would otherwise be accepted
// as the original instance — sessions then land in the wrong repo.
//
// Only a positive contradiction fails. An instance that cannot report
// its root (older opencode, unexpected payload) is left alone.
func probeIdentity(ctx context.Context, client *http.Client, endpoint, repoRoot string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/project/current", nil)
	if err != nil {
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var payload struct {
		ID       string `json:"id"`
		Worktree string `json:"worktree"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil || payload.Worktree == "" {
		return nil
	}
	if payload.ID == "global" {
		return probeGlobalDirectory(ctx, client, endpoint, repoRoot)
	}
	if sameDir(payload.Worktree, repoRoot) {
		return nil
	}
	return fmt.Errorf("%w: %w: endpoint serves %q, expected %q", ErrProbeUnreachable, ErrProbeIdentityMismatch, payload.Worktree, repoRoot)
}

// Non-Git projects share the global project whose worktree is "/". Its
// /path directory identifies the server's actual launch directory; never
// supply a directory query, which would change the identity being checked.
func probeGlobalDirectory(ctx context.Context, client *http.Client, endpoint, directory string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/path", nil)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrProbeUnreachable, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrProbeUnreachable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %w: directory identity HTTP %d", ErrProbeUnreachable, ErrProbeNotReady, resp.StatusCode)
	}
	var payload struct {
		Directory string `json:"directory"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil || payload.Directory == "" {
		return fmt.Errorf("%w: %w: invalid directory identity", ErrProbeUnreachable, ErrProbeNotReady)
	}
	if !sameDir(payload.Directory, directory) {
		return fmt.Errorf("%w: %w: endpoint serves %q, expected %q", ErrProbeUnreachable, ErrProbeIdentityMismatch, payload.Directory, directory)
	}
	return nil
}

// ProbeV2Identity requires a readable, matching server-default location before
// a machine-wide mutation. Never send a directory query: it would ask an
// unrelated server to open that path instead of verifying its default location.
func ProbeV2Identity(ctx context.Context, client *http.Client, endpoint, root string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultProbeClient.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/api/location", nil)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrProbeUnreachable, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ocapi.ErrAuthentication) {
			return err
		}
		return fmt.Errorf("%w: %w", ErrProbeUnreachable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %w: v2 identity HTTP %d", ErrProbeUnreachable, ErrProbeNotReady, resp.StatusCode)
	}
	var location struct {
		Directory string `json:"directory"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&location); err != nil || location.Directory == "" {
		return fmt.Errorf("%w: %w: invalid v2 location identity", ErrProbeUnreachable, ErrProbeNotReady)
	}
	if !sameDir(location.Directory, root) {
		return fmt.Errorf("%w: %w: endpoint serves %q, expected %q", ErrProbeUnreachable, ErrProbeIdentityMismatch, location.Directory, root)
	}
	return nil
}

// sameDir compares two paths, falling back to symlink resolution so a
// symlinked checkout (/tmp vs /private/tmp on macOS) is not read as a
// different project.
func sameDir(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

var defaultProbeClient = &http.Client{Timeout: 2 * time.Second}
