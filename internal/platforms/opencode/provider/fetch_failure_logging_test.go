package opencode

import (
	"context"
	"errors"
	"testing"
	"time"

	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func TestFetchFailureWarningIdentityAndExpiry(t *testing.T) {
	fetchFailureLogs.reset()
	t.Cleanup(fetchFailureLogs.reset)
	logger := log.StandardLogger()
	oldHooks := logger.ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { logger.ReplaceHooks(oldHooks) })
	hook := logtest.NewLocal(logger)
	err := errors.New("upstream unavailable")
	fields := log.Fields{"port": "warning-test", "endpoint": "/agent", "native_session_id": "one"}
	warn := func() { logFetchFailure(err, fields, "catalog failed") }
	warn()
	fields["native_session_id"] = "two"
	warn() // Session changes on the same machine do not repeat a warning.
	if got := len(hook.AllEntries()); got != 1 {
		t.Fatalf("same upstream: entries = %d, want 1", got)
	}
	fetchFailureLogs.mu.Lock()
	for key, entry := range fetchFailureLogs.entries {
		entry.expiresAt = time.Now().Add(-time.Second)
		fetchFailureLogs.entries[key] = entry
	}
	fetchFailureLogs.mu.Unlock()
	warn()
	fields["endpoint"] = "/command"
	warn()
	fields["port"] = "other-machine"
	warn()
	logFetchFailure(errors.New("new failure"), fields, "catalog failed")
	fields["path"] = "/provider"
	warn()
	delete(fields, "port")
	warn()
	fields["native_session_id"] = "three"
	warn() // Without a port, unrelated session failures stay distinct.
	if got := len(hook.AllEntries()); got != 8 {
		t.Fatalf("distinct or expired failures: entries = %d, want 8", got)
	}
}

func TestFetchFailureWarningCancellationAndSharedFailure(t *testing.T) {
	logger := log.StandardLogger()
	oldHooks := logger.ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { logger.ReplaceHooks(oldHooks) })
	oldLevel := logger.GetLevel()
	logger.SetLevel(log.DebugLevel)
	t.Cleanup(func() { logger.SetLevel(oldLevel) })
	hook := logtest.NewLocal(logger)
	for _, err := range []error{context.Canceled, errFetchFailed} {
		logFetchFailure(err, log.Fields{"port": "quiet-test"}, "catalog failed")
	}
	if got := len(hook.AllEntries()); got != 2 {
		t.Fatalf("debug entries = %d, want 2", got)
	}
	for _, entry := range hook.AllEntries() {
		if entry.Level != log.DebugLevel {
			t.Fatalf("level = %v, want DEBUG", entry.Level)
		}
	}
}

func TestCatalogFailureWarningInvalidation(t *testing.T) {
	for _, tc := range []struct {
		name       string
		invalidate func()
	}{
		{"catalog reload", func() { InvalidateCatalogsForPort("invalidation-test") }},
		{"backend reset", ResetCaches},
		{"port disappeared", func() { New(nil, nil, nil, ocapi.Auth{}).ClearPromptsForPort("invalidation-test") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fetchFailureLogs.reset()
			t.Cleanup(fetchFailureLogs.reset)
			logger := log.StandardLogger()
			oldHooks := logger.ReplaceHooks(make(log.LevelHooks))
			t.Cleanup(func() { logger.ReplaceHooks(oldHooks) })
			hook := logtest.NewLocal(logger)
			warn := func() {
				logFetchFailure(context.DeadlineExceeded, log.Fields{"port": "invalidation-test", "endpoint": "/agent"}, "catalog failed")
			}
			warn()
			warn()
			tc.invalidate()
			warn()
			if got := len(hook.AllEntries()); got != 2 {
				t.Fatalf("entries = %d, want 2 across invalidation", got)
			}
		})
	}
}
