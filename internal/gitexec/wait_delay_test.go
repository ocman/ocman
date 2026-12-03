package gitexec

import (
	"testing"
	"time"
)

func TestWithWaitDelay(t *testing.T) {
	cmd := Command(t.Context(), "status")
	if cmd.cmd.WaitDelay != DefaultWaitDelay {
		t.Fatalf("git commands default to %v to bound the output drain, got %v", DefaultWaitDelay, cmd.cmd.WaitDelay)
	}
	if got := cmd.WithWaitDelay(100 * time.Millisecond); got != cmd || cmd.cmd.WaitDelay != 100*time.Millisecond {
		t.Fatal("WithWaitDelay did not override the default and return the command")
	}
}
