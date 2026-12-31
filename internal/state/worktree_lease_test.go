package state

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestWorktreeScopeOverlap(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	checkout := filepath.Join(root, "wt", "one")
	alias, dangling, loop := filepath.Join(root, "alias"), filepath.Join(root, "dangling"), filepath.Join(root, "loop")
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{alias: filepath.Join(root, "wt"), dangling: filepath.Join(root, "gone"), loop: loop} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	removal := DirectoryScope("local", checkout, "ocm_a", "ocm_b")
	for name, tc := range map[string]struct {
		scope WorktreeScope
		want  bool
	}{
		"its session":                  {SessionScope("ocm_b"), true},
		"another session":              {SessionScope("ocm_c"), false},
		"session by another ID":        {SessionScope("ses_native"), true},
		"no session":                   {SessionScope(""), true},
		"the checkout":                 {DirectoryScope("", checkout), true},
		"inside it":                    {DirectoryScope("local", checkout+"/pkg/new"), true},
		"around it":                    {DirectoryScope("local", root), true},
		"everything on disk":           {DirectoryScope("local", "/"), true},
		"different case":               {DirectoryScope("local", filepath.Join(root, "WT", "One")), true},
		"through a symlink":            {DirectoryScope("local", filepath.Join(alias, "one")), true},
		"missing, through a symlink":   {DirectoryScope("local", filepath.Join(alias, "one", "new", "dir")), true},
		"symlink to nowhere":           {DirectoryScope("local", dangling), true},
		"path that cannot be resolved": {DirectoryScope("local", filepath.Join(loop, "x")), true},
		"relative path":                {DirectoryScope("local", "one"), true},
		"no path":                      {DirectoryScope("local", ""), true},
		"sibling":                      {DirectoryScope("local", filepath.Join(root, "wt", "one-more")), false},
		"same path, another machine":   {DirectoryScope("r-box", checkout), false},
		"unknown":                      {WorktreeScope{}, true},
	} {
		if got := tc.scope.overlaps(removal); got != tc.want {
			t.Errorf("%s: overlaps = %v, want %v", name, got, tc.want)
		}
		if got := removal.overlaps(tc.scope); got != tc.want {
			t.Errorf("%s, reversed: overlaps = %v, want %v", name, got, tc.want)
		}
	}
}

func leaseDB(t *testing.T) *DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func TestRemovalOnlyHoldsBackItsOwnSessions(t *testing.T) {
	d := leaseDB(t)
	for id, session := range map[string]string{"q_one": "ocm_one", "q_two": "ocm_two"} {
		if err := d.EnqueueMessage(t.Context(), QueuedMessage{ID: id, Platform: "fake", SessionID: session, Text: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	changes := map[string]func(ctx context.Context, session, queued string) error{
		"archive":   func(ctx context.Context, s, _ string) error { return d.ArchiveSession(ctx, "fake", s, 1) },
		"unarchive": func(ctx context.Context, s, _ string) error { return d.UnarchiveSession(ctx, "fake", s) },
		"pin":       func(ctx context.Context, s, _ string) error { return d.PinSession(ctx, "fake", s) },
		"unpin":     func(ctx context.Context, s, _ string) error { return d.UnpinSession(ctx, "fake", s) },
		"seen":      func(ctx context.Context, s, _ string) error { return d.MarkSessionSeen(ctx, "fake", s, 1) },
		"snooze":    func(ctx context.Context, s, _ string) error { return d.SnoozeSession(ctx, "fake", s, 1<<62) },
		"enqueue": func(ctx context.Context, s, q string) error {
			return d.EnqueueMessage(ctx, QueuedMessage{ID: q + "-new", Platform: "fake", SessionID: s, Text: "x"})
		},
		"reorder": func(ctx context.Context, _, q string) error { _, err := d.MoveQueuedMessage(ctx, q, 1); return err },
		"dequeue": func(ctx context.Context, _, q string) error {
			_, err := d.DeleteQueuedMessage(ctx, q+"-new")
			return err
		},
	}
	for _, name := range []string{"archive", "unarchive", "pin", "unpin", "seen", "snooze", "enqueue", "reorder", "dequeue"} {
		change := changes[name]
		_, release := d.WorktreeMaintenance(t.Context(), DirectoryScope("local", "/p/.worktrees/r/one", "ocm_one"))
		if err := change(t.Context(), "ocm_two", "q_two"); err != nil { // would hang the test
			t.Fatalf("%s: %v", name, err)
		}
		done := make(chan error, 1)
		go func() { done <- change(t.Context(), "ocm_one", "q_one") }()
		waitForWorktreeWaiter(t, d)
		select {
		case <-done:
			t.Errorf("%s: went ahead during the removal of its checkout", name)
			done <- nil
		default:
		}
		release()
		if err := <-done; err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// waitForWorktreeWaiter returns once someone waits for a lease, or after a while.
func waitForWorktreeWaiter(t *testing.T, d *DB) {
	t.Helper()
	for range 200 {
		d.worktreeLeases.mu.Lock()
		waiting := d.worktreeLeases.changed != nil
		d.worktreeLeases.mu.Unlock()
		if waiting {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func TestWorktreeLeaseWaiting(t *testing.T) {
	one, two := DirectoryScope("local", "/p/.worktrees/r/one", "ocm_one"), DirectoryScope("local", "/p/.worktrees/r/two", "ocm_two")
	// start takes a lease in the background and reports whether it has it yet.
	start := func(take func() func()) (held func() bool, release func()) {
		got := make(chan func(), 1)
		go func() { got <- take() }()
		var done func()
		held = func() bool {
			synctest.Wait()
			select {
			case done = <-got:
			default:
			}
			return done != nil
		}
		return held, func() { done() }
	}
	activity := func(d *DB, ctx context.Context, scope WorktreeScope) func() func() {
		return func() func() { _, release := d.WorktreeActivity(ctx, scope); return release }
	}
	maintenance := func(d *DB, ctx context.Context, scope WorktreeScope) func() func() {
		return func() func() { _, release := d.WorktreeMaintenance(ctx, scope); return release }
	}

	t.Run("removals of different checkouts run together", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := &DB{}
			_, releaseOne := d.WorktreeMaintenance(t.Context(), one)
			again, releaseAgain := start(maintenance(d, t.Context(), one))
			_, releaseTwo := d.WorktreeMaintenance(t.Context(), two)
			if again() {
				t.Error("two removals held one checkout")
			}
			releaseTwo()
			if again() {
				t.Error("an unrelated release let a second removal in")
			}
			releaseOne()
			if !again() {
				t.Fatal("the release did not let the next removal in")
			}
			releaseAgain()
		})
	})

	t.Run("a waiting removal holds back new work in its scope only", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := &DB{}
			ctx, releaseWork := d.WorktreeActivity(t.Context(), SessionScope("ocm_one"))
			removal, releaseRemoval := start(maintenance(d, t.Context(), one))
			if removal() {
				t.Fatal("removal crossed admitted work")
			}
			_, releaseOther := d.WorktreeActivity(t.Context(), SessionScope("ocm_two"))
			releaseOther()
			late, releaseLate := start(activity(d, t.Context(), SessionScope("ocm_one")))
			if late() {
				t.Error("new work overtook the waiting removal")
			}
			// Work already admitted reaches into the directory: waiting here would
			// be a deadlock, because the removal waits for that work.
			_, releaseNested := d.WorktreeActivity(ctx, DirectoryScope("local", "/p/.worktrees/r/one"))
			releaseWork()
			if removal() {
				t.Error("removal ignored the nested lease")
			}
			releaseNested()
			if !removal() || late() {
				t.Fatal("the removal should go first")
			}
			releaseRemoval()
			if !late() {
				t.Fatal("work stayed blocked after the removal")
			}
			releaseLate()
		})
	})

	t.Run("nested work outside its lease waits for that removal", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := &DB{}
			ctx, releaseWork := d.WorktreeActivity(t.Context(), DirectoryScope("local", "/p/r"))
			_, releaseRemoval := d.WorktreeMaintenance(t.Context(), one)
			nested, releaseNested := start(activity(d, ctx, SessionScope("ocm_one")))
			if nested() {
				t.Error("nested work crossed a removal it is not part of")
			}
			releaseRemoval()
			if !nested() {
				t.Fatal("nested work stayed blocked")
			}
			releaseNested()
			releaseWork()
		})
	})

	t.Run("a holder does not wait for itself", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := &DB{}
			ctx, release := d.WorktreeMaintenance(t.Context(), one)
			for _, scope := range []WorktreeScope{one, two, {}} {
				inner, done := d.WorktreeActivity(ctx, scope)
				if inner != ctx {
					t.Error("nested activity took another lease")
				}
				done()
				if _, done, err := d.TryWorktreeMaintenance(ctx, scope); err != nil {
					t.Error(err)
				} else {
					done()
				}
			}
			release()
			ctx, release = d.WorktreeActivity(t.Context(), DirectoryScope("local", "/p/.worktrees/r"))
			if inner, _ := d.WorktreeActivity(ctx, DirectoryScope("local", "/p/.worktrees/r/one")); inner != ctx {
				t.Error("activity inside a held directory took another lease")
			}
			release()
			if len(d.worktreeLeases.held) != 0 {
				t.Errorf("%d leases leaked", len(d.worktreeLeases.held))
			}
		})
	})

	t.Run("an optional removal gives up without holding work back", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := &DB{}
			_, releaseWork := d.WorktreeActivity(t.Context(), SessionScope("ocm_one"))
			ctx, cancel := context.WithCancel(t.Context())
			failed := make(chan error, 1)
			go func() { _, _, err := d.TryWorktreeMaintenance(ctx, one); failed <- err }()
			synctest.Wait()
			_, release := d.WorktreeActivity(t.Context(), SessionScope("ocm_one"))
			release()
			cancel()
			if err := <-failed; err == nil {
				t.Error("took a lease beside other work")
			}
			releaseWork()
		})
	})
}
