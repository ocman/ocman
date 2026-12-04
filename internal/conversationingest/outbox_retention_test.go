package conversationingest

import (
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/statev2"
)

type recordingReporter struct{ failure error }

func (r *recordingReporter) Report(module.Progress) error { return nil }
func (r *recordingReporter) Fail(err error)               { r.failure = err }

// TestOutboxPruneFailureReachesScheduleReceipt keeps the scheduled receipt
// honest: a failed prune must fail the Background task iteration, not
// succeed quietly with only a log line behind it.
func TestOutboxPruneFailureReachesScheduleReceipt(t *testing.T) {
	store, err := statev2.Open(filepath.Join(t.TempDir(), "state_conv.db"))
	if err != nil {
		t.Fatal(err)
	}
	reporter := &recordingReporter{}
	ctx := module.WithProgressReporter(t.Context(), reporter)
	NewModule(Deps{Store: store}).pruneChangeOutbox(ctx)
	if reporter.failure != nil {
		t.Fatalf("clean prune reported a failure: %v", reporter.failure)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	NewModule(Deps{Store: store}).pruneChangeOutbox(ctx)
	if reporter.failure == nil {
		t.Fatal("scheduled receipt recorded success for a failed prune")
	}
}
