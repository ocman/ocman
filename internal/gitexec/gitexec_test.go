package gitexec

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/srvtiming"
)

func TestCommandIgnoresCoreBare(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	linked := filepath.Join(t.TempDir(), "linked")
	for _, args := range [][]string{
		{"init", dir},
		{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "core.hooksPath=/dev/null", "commit", "--allow-empty", "-m", "fixture"},
		{"-C", dir, "worktree", "add", "-b", "linked", linked},
		{"-C", dir, "config", "core.bare", "true"},
	} {
		if out, err := Command(ctx, args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	for _, root := range []string{dir, linked} {
		if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("hello"), 0o644); err != nil {
			t.Fatal(err)
		}
		nested := filepath.Join(root, "nested")
		if err := os.Mkdir(nested, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{root, nested} {
			out, err := Output(ctx, target, "status", "--porcelain")
			if err != nil || out != "?? untracked.txt" {
				t.Fatalf("status in %s with core.bare=true = %q, %v", target, out, err)
			}
		}
	}
	if bare, err := Output(ctx, dir, "config", "--local", "core.bare"); err != nil || bare != "true" {
		t.Fatalf("stored core.bare = %q, %v, want unchanged true", bare, err)
	}
}

func TestCommandPreservesBareRepository(t *testing.T) {
	ctx := context.Background()
	parent := t.TempDir()
	bare := filepath.Join(parent, "bare.git")
	for _, args := range [][]string{{"init", parent}, {"init", "--bare", bare}} {
		if out, err := Command(ctx, args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if out, err := Output(ctx, bare, "rev-parse", "--is-bare-repository"); err != nil || out != "true" {
		t.Fatalf("bare repository = %q, %v, want true", out, err)
	}
	if root := checkoutRoot(t.TempDir()); root != "" {
		t.Fatalf("non-repository checkout root = %q", root)
	}
	if root := checkoutRoot(filepath.Join(t.TempDir(), "missing")); root != "" {
		t.Fatalf("missing directory checkout root = %q", root)
	}
}

func TestWithSlotHonorsCancellationWhileWaiting(t *testing.T) {
	for range cap(processSlots) {
		processSlots <- struct{}{}
	}
	t.Cleanup(func() {
		for range cap(processSlots) {
			<-processSlots
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	ran := false
	_, err := withSlot(ctx, func() (struct{}, error) {
		ran = true
		return struct{}{}, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context.DeadlineExceeded", err)
	}
	if ran {
		t.Fatal("command ran despite cancellation while waiting for a slot")
	}
}

func TestWithSlotReleasesAfterPanic(t *testing.T) {
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic")
			}
		}()
		_, _ = withSlot(context.Background(), func() (struct{}, error) {
			panic("boom")
		})
	}()
	if len(processSlots) != 0 {
		t.Fatalf("panic leaked a process slot: %d still occupied", len(processSlots))
	}
}

// waitingContext reports when a command starts to wait for a slot: only the
// select that waits asks for Done.
type waitingContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *waitingContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestWithSlotRecordsOnlyRealWaits(t *testing.T) {
	timings := srvtiming.NewCollector()
	ctx := srvtiming.WithCollector(t.Context(), timings)
	run := func() (struct{}, error) { return struct{}{}, nil }
	if _, err := withSlot(ctx, run); err != nil || timings.Header() != "" {
		t.Fatalf("free slot recorded %q, err=%v", timings.Header(), err)
	}

	for range cap(processSlots) {
		processSlots <- struct{}{}
	}
	done := make(chan error, 1)
	contended := &waitingContext{Context: ctx, waiting: make(chan struct{})}
	go func() {
		_, err := withSlot(contended, run)
		done <- err
	}()
	<-contended.waiting
	for range cap(processSlots) {
		<-processSlots
	}
	if err := <-done; err != nil || !strings.Contains(timings.Header(), "git_slot_wait;dur=") {
		t.Fatalf("waiting for a slot recorded %q, err=%v", timings.Header(), err)
	}
}
