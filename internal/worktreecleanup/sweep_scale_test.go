package worktreecleanup

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// addCheckouts gives the fixture n more checkouts, each with one quiet session.
func (f *fixture) addCheckouts(n int) []string {
	var ids []string
	for i := range n {
		id := fmt.Sprintf("extra-%d", i)
		path := "/projects/.worktrees/repo/" + id
		f.p.SessionList = append(f.p.SessionList, db.Session{ID: id, Directory: path, TimeUpdated: 100, Status: db.StatusDone})
		f.h.entries = append(f.h.entries, git.Worktree{Path: path, Branch: id, Head: "abc"})
		ids = append(ids, id)
	}
	return ids
}

func TestSweepLoadsArchiveHistoryOnceForAllCheckouts(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})
	f := newFixture(t)
	for i, id := range f.addCheckouts(20) {
		if i%2 == 0 { // both retained and removed checkouts must stay cheap
			f.archive(t, id, f.now.Add(-retention-time.Hour))
		}
	}
	exporter.Reset()
	// The fake host forgets every checkout after one removal, so only the first
	// is removed; the other archived ones still reach the final check.
	f.sweep(t, 1)
	loads := 0
	for _, span := range exporter.GetSpans() {
		for _, attr := range span.Attributes {
			statement := attr.Value.String()
			if strings.Contains(statement, "archived_at") && strings.HasSuffix(strings.TrimSpace(statement), "FROM archived_session") {
				loads++
			}
		}
	}
	if loads != 1 {
		t.Fatalf("sweep of 21 checkouts loaded the whole archive %d times, want 1", loads)
	}
}

func TestSweepTargetsHoldOnlyTheirOwnSessions(t *testing.T) {
	f := newFixture(t)
	f.addCheckouts(20)
	f.p.SessionList = append(f.p.SessionList,
		db.Session{ID: "nested", Directory: testPath + "/nested/deep"},
		db.Session{ID: "unclean", Directory: "/projects/.worktrees//repo/session-1/"},
		db.Session{ID: "prefix", Directory: testPath + "0"},
		db.Session{ID: "main", Directory: "/projects/repo"},
		db.Session{ID: "none"})
	report := newSweepReport()
	owners, failed := f.m.inventory(t.Context())
	targets, _ := f.m.sweepTargets(owners, failed, report.log)
	if len(targets) != 22 {
		t.Fatalf("targets = %d, want 22", len(targets))
	}
	for _, target := range targets {
		var got, want []string
		for _, s := range target.rows {
			got = append(got, s.ID)
		}
		for _, s := range owners["local"] {
			if within(target.path, s.Directory) {
				want = append(want, s.ID)
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s carries %d sessions %v, want %v", target.path, len(got), got, want)
		}
	}
}

func TestIneligibleCheckoutsDoNotWaitForTheMaintenanceLease(t *testing.T) {
	f := newFixture(t)
	if err := f.store.UnarchiveSession(t.Context(), "fake", "s1"); err != nil {
		t.Fatal(err)
	}
	_, release := f.store.WorktreeActivity(t.Context(), state.WorktreeScope{})
	done := make(chan error, 1)
	go func() { done <- f.m.Sweep(t.Context()) }()
	select {
	case err := <-done:
		release()
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		release()
		<-done
		t.Fatal("rejecting an unarchived checkout needed the exclusive lease")
	}
}

// Archive state read at the start of the sweep must never authorize a removal.
func TestSweepRechecksArchivesImmediatelyBeforeRemoval(t *testing.T) {
	for _, change := range []string{"unarchived", "snoozed"} {
		t.Run(change, func(t *testing.T) {
			f := newFixture(t)
			for _, id := range f.addCheckouts(1) {
				f.archive(t, id, f.now.Add(-retention-time.Hour))
			}
			entries := f.h.entries
			f.h.beforeRemove = func(ctx context.Context, req hostsvc.CleanupWorktreeRequest) error {
				for _, id := range []string{"s1", "extra-0"} {
					if id == req.Sessions[0].SessionID {
						continue
					}
					if change == "unarchived" {
						if err := f.store.UnarchiveSession(ctx, "fake", id); err != nil {
							return err
						}
					} else if _, err := f.store.SQL().ExecContext(ctx, `UPDATE archived_session SET snoozed_until = 123 WHERE session_id = ?`, id); err != nil {
						return err
					}
				}
				return nil
			}
			listed := &relistingHost{cleanupHost: f.h, entries: entries}
			router := hostsvc.NewRouter(listed)
			f.m.d.Router = func() *hostsvc.Router { return router }
			f.sweep(t, 1)
		})
	}
}

// A subagent whose own archive is cleared mid-sweep falls back to its parent's
// older archive, which must start a grace period for its later activity.
func TestStaleSnapshotDoesNotRecordActivity(t *testing.T) {
	f := newFixture(t)
	f.addCheckouts(1)
	f.archive(t, "extra-0", f.now.Add(-retention-time.Hour))
	for _, parent := range []string{"s1", "extra-0"} {
		child, dir := parent+"-child", testPath
		if parent != "s1" {
			dir = "/projects/.worktrees/repo/" + parent
		}
		f.p.SessionList = append(f.p.SessionList, db.Session{ID: child, ParentID: parent, SourceChild: true, Directory: dir, TimeUpdated: 150, Status: db.StatusDone})
		f.archive(t, child, f.now.Add(-retention-time.Hour))
		execFixtureSQL(t, f, "UPDATE archived_session SET session_time_updated = 200 WHERE session_id = '"+child+"'")
	}
	listed := &relistingHost{cleanupHost: f.h, entries: f.h.entries}
	router := hostsvc.NewRouter(listed)
	f.m.d.Router = func() *hostsvc.Router { return router }
	f.h.beforeRemove = func(ctx context.Context, req hostsvc.CleanupWorktreeRequest) error {
		other := "s1-child"
		if req.Path == testPath {
			other = "extra-0-child"
		}
		return f.store.UnarchiveSession(ctx, "fake", other)
	}
	f.sweep(t, 1)
}

func TestRetainedCheckoutsStillRecordActivityWhenSeen(t *testing.T) {
	f := newFixture(t)
	f.p.SessionList[0].Status, f.p.SessionList[0].TimeUpdated = db.StatusBusy, 150
	f.sweep(t, 0)
	f.now = f.now.Add(retention)
	f.p.SessionList[0].Status = db.StatusDone
	f.sweep(t, 1) // the grace period ran from the first sweep, not from this one
}

// relistingHost keeps reporting every checkout after a removal.
type relistingHost struct {
	*cleanupHost
	entries []git.Worktree
}

func (h *relistingHost) ListWorktrees(context.Context, string) ([]git.Worktree, error) {
	return h.entries, nil
}

func TestSubagentInheritsArchiveOnlyFromSameCheckoutAndConnection(t *testing.T) {
	for _, tc := range []struct {
		name   string
		parent db.Session
		want   int
	}{
		{"same directory", db.Session{ID: "parent", Directory: testPath}, 1},
		{"nested directory", db.Session{ID: "parent", Directory: testPath + "/nested"}, 0},
		{"other checkout", db.Session{ID: "parent", Directory: "/projects/repo"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.parent.Status, tc.parent.TimeUpdated = db.StatusDone, 100
			f.archive(t, "parent", f.now.Add(-retention-time.Hour))
			f.p.SessionList = append(f.p.SessionList, tc.parent,
				db.Session{ID: "child", ParentID: "parent", SourceChild: true, Directory: testPath, Status: db.StatusDone, TimeUpdated: 100},
				db.Session{ID: "grandchild", ParentID: "child", SourceChild: true, Directory: testPath, Status: db.StatusDone, TimeUpdated: 100})
			f.sweep(t, tc.want)
		})
	}
	// The same native ID on another connection is a different session.
	rows := []session{{Session: db.Session{ID: "parent", Directory: testPath}, key: state.Key{Platform: "fake", SessionID: "parent"}, route: "cnx_other"}}
	child := session{Session: db.Session{ID: "child", ParentID: "parent", SourceChild: true, Directory: testPath}, key: state.Key{Platform: "fake", SessionID: "child"}, route: "fake"}
	archives := archiveIndex{rows[0].key: {Key: rows[0].key}}
	if _, ok := archiveFor(child, indexParents(rows), archives); ok {
		t.Fatal("inherited an archive through another connection")
	}
}

func BenchmarkSweepRetainedCheckouts(b *testing.B) {
	logger := log.StandardLogger()
	level := logger.GetLevel()
	logger.SetLevel(log.WarnLevel)
	b.Cleanup(func() { logger.SetLevel(level) })
	for _, checkouts := range []int{25, 100} {
		b.Run(fmt.Sprint(checkouts), func(b *testing.B) {
			f := newFixture(b)
			f.addCheckouts(checkouts)
			tx, err := f.store.SQL().Begin()
			if err != nil {
				b.Fatal(err)
			}
			for i := range 5_000 {
				id := fmt.Sprintf("history-%d", i)
				f.p.SessionList = append(f.p.SessionList, db.Session{ID: id, Directory: "/projects/repo", TimeUpdated: 100, Status: db.StatusDone})
				if _, err := tx.Exec(`INSERT INTO archived_session (platform, session_id, session_time_updated, archived_at) VALUES ('fake', ?, 100, 1)`, id); err != nil {
					b.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				if err := f.m.Sweep(b.Context()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestSweepFailsWhenArchivesCannotBeRead(t *testing.T) {
	f := newFixture(t)
	execFixtureSQL(t, f, "DROP TABLE archived_session")
	if err := f.m.Sweep(t.Context()); err == nil || len(f.h.removed) != 0 {
		t.Fatalf("sweep without archive state: removed=%d err=%v", len(f.h.removed), err)
	}
}

// Most checkouts of a long-lived project were removed long ago.
func BenchmarkSweepGoneCheckouts(b *testing.B) {
	logger := log.StandardLogger()
	level := logger.GetLevel()
	logger.SetLevel(log.WarnLevel)
	b.Cleanup(func() { logger.SetLevel(level) })
	f := newFixture(b)
	for _, id := range f.addCheckouts(1_500) {
		f.archive(b, id, f.now.Add(-retention-time.Hour))
		if _, err := f.m.observe(b.Context(), state.Key{Platform: "fake", SessionID: id}, 100, 100); err != nil {
			b.Fatal(err)
		}
		if err := f.m.touchDirectory(b.Context(), "local", "/projects/.worktrees/repo/"+id); err != nil {
			b.Fatal(err)
		}
	}
	f.now = f.now.Add(2 * retention)
	f.h.entries = nil
	for b.Loop() {
		if err := f.m.Sweep(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}
