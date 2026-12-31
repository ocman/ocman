package conversationingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/statev2"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func TestRetentionSuccessLogsAtDebug(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state_conv.db")
	store, err := statev2.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.RegisterInstance(t.Context(), statev2.Instance{
		ID: "test", OwnerID: "owner", Platform: "test", SourceKey: "test",
	}); err != nil {
		t.Fatal(err)
	}
	old := statev2.Batch{
		Session: statev2.Session{
			Key:       statev2.Key{InstanceID: "test", SessionID: "old"},
			CreatedAt: 10, UpdatedAt: 20,
		},
		Messages: []statev2.Message{{
			ID: "message", Role: "assistant", CreatedAt: 11, CompletedAt: 19,
		}},
		Parts: []statev2.Part{{
			ID: "tool", MessageID: "message", Kind: "tool",
			Extensions: json.RawMessage(`{"tool":"bash","callID":"call","state":{"input":{"command":"ls","patch":"discarded patch"},"status":"completed","output":"discarded output","metadata":{"output":"discarded metadata"}}}`),
		}},
	}
	if _, err := store.Commit(t.Context(), old); err != nil {
		t.Fatal(err)
	}
	// Commit already compacts expired raw messages. Seed one from before expiry.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), "UPDATE message SET extensions = ? WHERE id = ?", `{"metadata":{"role":"assistant"},"native":{"Type":"assistant","UpdatedAt":11,"Data":{"content":[]}}}`, "message"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Commit(t.Context(), statev2.Batch{
		Session: statev2.Session{Key: statev2.Key{InstanceID: "test", SessionID: "new"}},
	}); err != nil {
		t.Fatal(err)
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
	m := NewModule(Deps{Store: store})
	for _, tt := range []struct {
		message    string
		countField string
		run        func(context.Context)
	}{
		{"change outbox prune slice processed", "rows", m.pruneChangeOutbox},
		{"archived conversation tool details", "tools", func(ctx context.Context) { m.sweepTools(ctx) }},
		{"raw conversation history sweep slice processed", "messages", m.sweepRawHistory},
	} {
		t.Run(tt.countField, func(t *testing.T) {
			hook.Reset()
			tt.run(t.Context())
			entry := hook.LastEntry()
			if entry == nil || entry.Message != tt.message || entry.Level != log.DebugLevel || entry.Data[tt.countField] != int64(1) {
				t.Fatalf("expected %q at debug with %s=1, got %+v", tt.message, tt.countField, entry)
			}
		})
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
