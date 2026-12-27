package ocruntime

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/testutil"
)

// staleInstance creates an instance directory last used long ago.
func staleInstance(t *testing.T, directory, name string) string {
	t.Helper()
	dir := filepath.Join(directory, name)
	if err := os.MkdirAll(filepath.Join(dir, "spool"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "spool", "session"), []byte("conversation"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func age(t *testing.T, path string) {
	t.Helper()
	old := time.Now().Add(-2 * InstanceGrace)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

func listen(t *testing.T, dir string) net.Listener {
	t.Helper()
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func TestSweepRemovesOnlyDeadUnmanagedInstances(t *testing.T) {
	parent := testutil.ShortTempDir(t, "sw-") // short: unix socket path limit
	directory := filepath.Join(parent, "p")
	const root, nonce = "-0123456789ab-abcdef-", "00000000000"
	names := map[string]string{
		"dead":    "codex" + root + nonce + "1",
		"crashed": "claudecode" + root + nonce + "2",
		"plain":   "antigravity-0123456789ab-0-" + nonce + "3",
		"managed": "codex" + root + nonce + "4",
		"tmux":    "codex" + root + nonce + "5",
		"unsure":  "codex" + root + nonce + "6",
		"serving": "codex" + root + nonce + "7",
		"recent":  "codex" + root + nonce + "8",
		"foreign": "codex-notes",
		"longer":  "codex" + root + nonce + "9-backup",
	}
	for state, name := range names {
		dir := staleInstance(t, directory, name)
		switch state {
		case "serving":
			listen(t, dir)
		case "crashed": // the socket file outlives a killed supervisor
			l := listen(t, dir)
			l.(*net.UnixListener).SetUnlinkOnClose(false)
			_ = l.Close()
		case "dead":
			outside := filepath.Join(parent, "outside")
			if err := os.WriteFile(outside, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(parent, filepath.Join(dir, "link")); err != nil {
				t.Fatal(err)
			}
		}
		if state != "recent" {
			age(t, dir)
		}
	}
	// An alias with an instance's name must not lead the deletion elsewhere.
	target := staleInstance(t, parent, "target")
	age(t, target)
	alias := filepath.Join(directory, "codex"+root+nonce+"a")
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	alive := func(_ context.Context, name string) (bool, error) {
		if name == names["unsure"] {
			return false, errors.New("tmux unavailable")
		}
		return name == names["tmux"], nil
	}
	removed, err := sweepInstances(t.Context(), directory, map[string]bool{names["managed"]: true}, alive)
	if err == nil || removed != 3 {
		t.Fatalf("removed %d, %v; want 3 and the failed probe reported", removed, err)
	}
	for state, name := range names {
		_, err := os.Stat(filepath.Join(directory, name, "spool", "session"))
		if gone := errors.Is(err, os.ErrNotExist); gone != slices.Contains([]string{"dead", "crashed", "plain"}, state) {
			t.Errorf("%s instance: removed=%v", state, gone)
		}
	}
	for _, path := range []string{filepath.Join(target, "spool", "session"), alias, filepath.Join(parent, "outside")} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("sweep escaped the runtime directory: %v", err)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := sweepInstances(ctx, directory, nil, alive); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled sweep: %v", err)
	}
	if n, err := SweepInstances(t.Context(), filepath.Join(parent, "missing"), nil); n != 0 || err != nil {
		t.Fatalf("no runtimes yet: %d %v", n, err)
	}
	if _, err := SweepInstances(t.Context(), filepath.Join(parent, "outside"), nil); err == nil {
		t.Fatal("unreadable runtime directory ignored")
	}
}

// A launching supervisor has neither a session nor a socket yet.
func TestRecentInstanceIsNeverConfirmedGone(t *testing.T) {
	bin := t.TempDir()
	testutil.WriteScript(t, filepath.Join(bin, "tmux"), "#!/bin/sh\nexit 1\n") // no session exists
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	directory := testutil.ShortTempDir(t, "gn-")
	const name = "claudecode-0123456789ab-abcdef-000000000001"
	dir := staleInstance(t, directory, name)
	if gone, err := InstanceGone(t.Context(), directory, name); err != nil || gone {
		t.Fatalf("launching supervisor: gone=%v %v", gone, err)
	}
	age(t, dir)
	if gone, err := InstanceGone(t.Context(), directory, name); err != nil || !gone {
		t.Fatalf("stopped supervisor: gone=%v %v", gone, err)
	}
	if gone, err := InstanceGone(t.Context(), directory, "missing"); err == nil || gone {
		t.Fatalf("missing instance: gone=%v %v", gone, err)
	}
}

func TestDiscardRequiresAStoppedInstanceOfThisRuntime(t *testing.T) {
	directory := testutil.ShortTempDir(t, "ds-")
	r := NewBackendRuntime("codex", "/binary", directory)
	r.launch = func(context.Context, string, []string) error { return nil }
	running := true
	r.alive = func(context.Context, string) (bool, error) { return running, nil }
	inst, err := r.Launch(t.Context(), LaunchSpec{RepoRoot: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(directory, inst.ID)
	kept := func(what string, inst *Instance) {
		t.Helper()
		if err := r.Discard(t.Context(), inst); err == nil {
			t.Errorf("%s accepted", what)
		}
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("%s removed the directory: %v", what, err)
		}
	}
	kept("running supervisor", inst)
	running = false
	l := listen(t, dir)
	kept("serving supervisor", inst)
	_ = l.Close()
	kept("nil instance", nil)
	for what, change := range map[string]func(*Instance){
		"another kind":     func(i *Instance) { i.Kind = KindNativeTmux },
		"another platform": func(i *Instance) { i.ID = "claudecode" + inst.ID[len("codex"):] },
		"another endpoint": func(i *Instance) { i.Endpoint = "unix:///tmp/s" },
		"a traversal":      func(i *Instance) { i.ID = "codex-/../" + inst.ID; i.Endpoint = "unix://" + dir + "/s" },
	} {
		other := *inst
		change(&other)
		kept(what, &other)
	}
	if err := r.Discard(t.Context(), inst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stopped supervisor kept its directory: %v", err)
	}
	if err := r.Discard(t.Context(), inst); err != nil {
		t.Fatalf("repeated discard: %v", err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	kept("a file", inst)
}
