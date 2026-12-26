package state

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"
)

type worktreeLeaseKey struct{}

type worktreeLease struct {
	db        *DB
	active    atomic.Bool
	exclusive bool
}

func (d *DB) holdsWorktreeLease(ctx context.Context, exclusive bool) bool {
	lease, _ := ctx.Value(worktreeLeaseKey{}).(*worktreeLease)
	return lease != nil && lease.db == d && lease.active.Load() && (!exclusive || lease.exclusive)
}

func (d *DB) worktreeLeaseContext(ctx context.Context, exclusive bool, unlock func()) (context.Context, func()) {
	lease := &worktreeLease{db: d, exclusive: exclusive}
	lease.active.Store(true)
	return context.WithValue(ctx, worktreeLeaseKey{}, lease), func() {
		if lease.active.CompareAndSwap(true, false) {
			unlock()
		}
	}
}

// WorktreeActivity excludes checkout cleanup while a mutation is admitted.
// Propagate the returned context through nested mutations to avoid relocking.
func (d *DB) WorktreeActivity(ctx context.Context) (context.Context, func()) {
	if d == nil || d.holdsWorktreeLease(ctx, false) {
		return ctx, func() {}
	}
	d.worktreeMu.RLock()
	return d.worktreeLeaseContext(ctx, false, d.worktreeMu.RUnlock)
}

// WorktreeMaintenance excludes archive changes and admitted session/terminal
// mutations until the safety checks and checkout removal have completed.
func (d *DB) WorktreeMaintenance(ctx context.Context) (context.Context, func()) {
	if d == nil || d.holdsWorktreeLease(ctx, true) {
		return ctx, func() {}
	}
	d.worktreeMu.Lock()
	return d.worktreeLeaseContext(ctx, true, d.worktreeMu.Unlock)
}

// TryWorktreeMaintenance is WorktreeMaintenance for callers that can do without
// it: it gives up when ctx ends and never blocks new activity while waiting.
func (d *DB) TryWorktreeMaintenance(ctx context.Context) (context.Context, func(), error) {
	if d == nil || d.holdsWorktreeLease(ctx, true) {
		return ctx, func() {}, nil
	}
	for !d.worktreeMu.TryLock() {
		select {
		case <-ctx.Done():
			return ctx, nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	leaseCtx, release := d.worktreeLeaseContext(ctx, true, d.worktreeMu.Unlock)
	return leaseCtx, release, nil
}

type ArchivedSession struct {
	Key
	ArchivedAt, TimeUpdated, SnoozedUntil int64
}

// ArchivedSessionRecords includes real archive timestamps, not just the
// resurface watermark. Snoozing alone must never authorize checkout deletion.
func (d *DB) ArchivedSessionRecords(ctx context.Context) ([]ArchivedSession, error) {
	return d.archivedSessionRecords(ctx, `SELECT platform, session_id, archived_at,
		session_time_updated, snoozed_until FROM archived_session`)
}

// ArchivedSessionRecordsFor is ArchivedSessionRecords limited to the given
// sessions, without reading the rest of the archive history.
func (d *DB) ArchivedSessionRecordsFor(ctx context.Context, keys []Key) ([]ArchivedSession, error) {
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	return d.archivedSessionRecords(ctx, `SELECT a.platform, a.session_id, a.archived_at,
		a.session_time_updated, a.snoozed_until
		FROM json_each(?) k CROSS JOIN archived_session a
		ON a.platform = json_extract(k.value, '$.Platform') AND a.session_id = json_extract(k.value, '$.SessionID')`, string(raw))
}

func (d *DB) archivedSessionRecords(ctx context.Context, query string, args ...any) ([]ArchivedSession, error) {
	rows, err := d.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ArchivedSession
	for rows.Next() {
		var v ArchivedSession
		if err := rows.Scan(&v.Platform, &v.SessionID, &v.ArchivedAt, &v.TimeUpdated, &v.SnoozedUntil); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
