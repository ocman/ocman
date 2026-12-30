package worktreecleanup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func cleanupLogHook(t *testing.T) *logtest.Hook {
	t.Helper()
	logger := log.StandardLogger()
	oldHooks, oldLevel := logger.ReplaceHooks(make(log.LevelHooks)), logger.GetLevel()
	t.Cleanup(func() { logger.ReplaceHooks(oldHooks); logger.SetLevel(oldLevel) })
	logger.SetLevel(log.InfoLevel)
	return logtest.NewGlobal()
}

func cleanupLogEntry(t *testing.T, hook *logtest.Hook, message string) *log.Entry {
	t.Helper()
	for _, entry := range hook.AllEntries() {
		if entry.Message == message {
			return entry
		}
	}
	t.Fatalf("missing log %q: %+v", message, hook.AllEntries())
	return nil
}

func TestCleanupLogsUnavailableOwnersAndEmptySweeps(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		setup        func(*fixture)
		blocker      string
	}{
		{"empty", "", func(f *fixture) { f.p.SessionList = nil }, ""},
		{"inventory", "inventory_unavailable", func(f *fixture) { f.p.SessionsErr = errors.New("private-error-canary") }, "inventory_read_failed"},
		{"deadline", "inventory_unavailable", func(f *fixture) {
			f.p.SessionsErr = errors.Join(errors.New("private-error-canary"), context.DeadlineExceeded)
		}, "inventory_read_timeout"},
		{"cancelled read", "inventory_unavailable", func(f *fixture) { f.p.SessionsErr = context.Canceled }, "inventory_read_cancelled"},
		{"not ready", "inventory_unavailable", func(f *fixture) { f.m.d.Ready = func(string) bool { return false } }, "initial_import_pending"},
		{"disconnected", "owner_disconnected", func(f *fixture) {
			f.p.PlatformID = "r-box:fake"
			f.m.d.Router = func() *hostsvc.Router { return hostsvc.NewRouter(nil) }
		}, ""},
		{"unsupported", "cleanup_unsupported", func(f *fixture) {
			router := hostsvc.NewRouter(&legacyCleanupHost{Host: f.h})
			f.m.d.Router = func() *hostsvc.Router { return router }
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.setup(f)
			hook := cleanupLogHook(t)
			if err := f.m.Sweep(t.Context()); err != nil {
				t.Fatal(err)
			}
			summary := cleanupLogEntry(t, hook, "worktree cleanup sweep")
			if summary.Data["checked"] != int64(0) || summary.Data["targets"] != int64(0) || summary.Data["status"] != "completed" {
				t.Fatalf("empty summary: %+v", summary.Data)
			}
			if tc.reason != "" {
				owner := cleanupLogEntry(t, hook, "worktree cleanup owner unavailable")
				wantOwner := "local"
				if tc.name == "disconnected" {
					wantOwner = "box"
				}
				if owner.Data["reason_code"] != tc.reason || owner.Data["remote_id"] != wantOwner || owner.Data["sweep_id"] != summary.Data["sweep_id"] || summary.Data["unavailable_owners"] != int64(1) {
					t.Fatalf("owner unavailable: %+v %+v", owner.Data, summary.Data)
				}
			}
			if tc.blocker != "" {
				blocker := cleanupLogEntry(t, hook, "worktree cleanup inventory blocked")
				if blocker.Data["platform"] != string(f.p.ID()) || blocker.Data["remote_id"] != "local" || blocker.Data["reason_code"] != tc.blocker || blocker.Data["sweep_id"] != summary.Data["sweep_id"] {
					t.Fatalf("inventory blocker: %+v", blocker.Data)
				}
				for _, value := range blocker.Data {
					if strings.Contains(fmt.Sprint(value), "private-error-canary") {
						t.Fatal("inventory blocker leaked the raw error")
					}
				}
			}
		})
	}
}

func TestCleanupLogsCancelledSweep(t *testing.T) {
	f := newFixture(t)
	hook := cleanupLogHook(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := f.m.Sweep(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	summary := cleanupLogEntry(t, hook, "worktree cleanup sweep")
	if summary.Data["status"] != "cancelled" || summary.Data["checked"] != int64(0) {
		t.Fatalf("cancelled sweep claimed completion: %+v", summary.Data)
	}
}

func TestCleanupLogsPartialSweepCancellation(t *testing.T) {
	f := newFixture(t)
	otherPath := "/projects/.worktrees/repo/session-2"
	f.p.SessionList = append(f.p.SessionList, db.Session{ID: "s2", Directory: otherPath, TimeUpdated: 100, Status: db.StatusDone})
	f.archive(t, "s2", f.now.Add(-retention))
	other := f.h.entries[0]
	other.Path = otherPath
	f.h.entries = append(f.h.entries, other)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.h.beforeRemove = func(context.Context, hostsvc.CleanupWorktreeRequest) error { cancel(); return nil }
	hook := cleanupLogHook(t)
	if err := f.m.Sweep(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	summary := cleanupLogEntry(t, hook, "worktree cleanup sweep")
	if summary.Data["status"] != "cancelled" || summary.Data["targets"] != int64(2) || summary.Data["checked"] != int64(1) || summary.Data["removed"] != int64(1) {
		t.Fatalf("partial sweep lost completed removal: %+v", summary.Data)
	}
	checkout := cleanupLogEntry(t, hook, "worktree cleanup checkout")
	if checkout.Data["reason_code"] != "receipt_write_failed" || checkout.Data["outcome"] != "removed" {
		t.Fatalf("failed acknowledgement hid the removal: %+v", checkout.Data)
	}
}

func TestCleanupLoggingPreservesErrorIdentity(t *testing.T) {
	err := cleanupError("owner_check_failed", platforms.ErrUnsupported)
	if !errors.Is(err, platforms.ErrUnsupported) || err.Error() != platforms.ErrUnsupported.Error() {
		t.Fatalf("logging changed error semantics: %v", err)
	}
	hook := cleanupLogHook(t)
	report := newSweepReport()
	report.finish(errors.New("private-error-canary"))
	if entry := cleanupLogEntry(t, hook, "worktree cleanup sweep"); entry.Data["status"] != "failed" {
		t.Fatalf("failed summary: %+v", entry.Data)
	}
}
