package conversationingest

import (
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/statev2"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func TestOutboxPruneSuccessLogsAtDebug(t *testing.T) {
	store, err := statev2.Open(filepath.Join(t.TempDir(), "state_conv.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.RegisterInstance(t.Context(), statev2.Instance{
		ID: "test", OwnerID: "owner", Platform: "test", SourceKey: "test",
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "second"} {
		_, err := store.Commit(t.Context(), statev2.Batch{
			Session: statev2.Session{
				Key: statev2.Key{InstanceID: "test", SessionID: id},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	logger := log.StandardLogger()
	previousHooks := logger.ReplaceHooks(make(log.LevelHooks))
	previousLevel := logger.GetLevel()
	t.Cleanup(func() {
		logger.ReplaceHooks(previousHooks)
		logger.SetLevel(previousLevel)
	})
	hook := logtest.NewGlobal()
	logger.SetLevel(log.DebugLevel)
	NewModule(Deps{Store: store}).pruneChangeOutbox(t.Context())
	entry := hook.LastEntry()
	if entry == nil || entry.Level != log.DebugLevel || entry.Data["rows"] != int64(1) {
		t.Fatalf("expected a debug entry for one deleted row, got %+v", entry)
	}
}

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
