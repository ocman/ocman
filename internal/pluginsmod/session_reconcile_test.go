package pluginsmod

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// TestPruneSessionOutboxUsesSessionIndex guards against the quadratic prune:
// without a session-ordered index the correlated lookup probes the
// (plugin_id, operation_id) index and scans every row of the plugin per row,
// which took minutes on a few thousand receipts.
func TestPruneSessionOutboxUsesSessionIndex(t *testing.T) {
	store := openStore(t)
	rows, err := store.SQL().QueryContext(t.Context(), `EXPLAIN QUERY PLAN `+pruneSessionOutboxSQL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(plan, "\n")
	if !strings.Contains(joined, "plugin_session_outbox_session") {
		t.Fatalf("prune lookup does not use the session index:\n%s", joined)
	}
}

// lifecyclePlatform reports every session busy and counts lifecycle reads, so
// a reconciliation sweep's cost is the number of sessions it checked.
type lifecyclePlatform struct {
	platforms.Platform
	mu    sync.Mutex
	reads map[string]int
}

func (p *lifecyclePlatform) SessionLifecycle(_ context.Context, id string) (*platforms.SessionLifecycle, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reads[id]++
	return &platforms.SessionLifecycle{Status: db.StatusBusy}, nil
}

func (p *lifecyclePlatform) take() map[string]int {
	p.mu.Lock()
	defer p.mu.Unlock()
	reads := p.reads
	p.reads = map[string]int{}
	return reads
}

func TestReconcileSessionCompletionsChecksOnlyRecentSessionsBetweenFullSweeps(t *testing.T) {
	p := &lifecyclePlatform{reads: map[string]int{}}
	m, _ := staleModule(t, p)
	ctx := t.Context()
	for _, id := range []string{"stale", "new", "receipt"} {
		if err := m.plugins.LinkPluginSession(ctx, "platform", id, "plugin"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.plugins.db.ExecContext(ctx, `UPDATE plugin_session SET created_at=0 WHERE session_id IN ('stale','receipt')`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	if _, err := m.plugins.db.ExecContext(ctx, `INSERT INTO plugin_session_outbox
		(plugin_id,platform_id,session_id,operation_id,text,status,created_at,updated_at)
		VALUES('plugin','platform','receipt','receipt:m1','answer','done',?,?),
		      ('plugin','platform','stale','stale:m1','answer','done',0,0)`, now, now); err != nil {
		t.Fatal(err)
	}

	all := map[string]int{"stale": 1, "new": 1, "receipt": 1}
	recent := map[string]int{"new": 1, "receipt": 1}
	for _, step := range []struct {
		name   string
		before func()
		want   map[string]int
	}{
		{name: "first sweep checks every session", want: all},
		{name: "later sweep checks recent sessions", want: recent},
		{name: "full sweep is due again", before: func() { m.lastFullSessionSweep = time.Now().Add(-fullSessionSweepInterval) }, want: all},
		{name: "sweep after a full sweep is recent again", want: recent},
	} {
		if step.before != nil {
			step.before()
		}
		m.ReconcileSessionCompletions(ctx)
		got := p.take()
		if len(got) != len(step.want) {
			t.Fatalf("%s: checked %v, want %v", step.name, got, step.want)
		}
		for id, n := range step.want {
			if got[id] != n {
				t.Fatalf("%s: checked %v, want %v", step.name, got, step.want)
			}
		}
	}
}

func TestListRecentPluginSessionSessionsReportsStoreErrors(t *testing.T) {
	store := openStore(t)
	s := NewStore(store)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListRecentPluginSessionSessions(t.Context(), time.Now()); err == nil {
		t.Fatal("closed store listed recent sessions")
	}
}
