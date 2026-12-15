package autoarchive

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/statev2"
)

// InitialImport tidies only a newly imported owner-local history. It does not
// change the separate, configurable inactivity policy or native source data.
func (m *Module) InitialImport(ctx context.Context, connection string, sessions []statev2.Session) error {
	if m.d.Store == nil {
		return nil
	}
	settings, err := m.Settings(ctx)
	if err != nil {
		return err
	}
	cutoff := time.Now().Add(-24 * time.Hour).UnixMilli()
	keep := 20
	if m.d.ImportCutoff != nil {
		choice, err := m.d.ImportCutoff(ctx, connection)
		if err != nil {
			return err
		}
		if choice != nil {
			keep, cutoff, settings.Enabled = 0, *choice, *choice > 0
		}
	}
	if !settings.Enabled {
		return m.d.Store.ArchiveInitialSessions(ctx, connection, nil)
	}
	var adapter platforms.Platform
	for _, entry := range m.d.Entries() {
		if string(entry.Key) == connection {
			adapter = entry.Platform
			break
		}
	}
	if adapter == nil || !adapter.Available(ctx) {
		return fmt.Errorf("initial import platform %q unavailable", connection)
	}
	// Hidden children and deleted sources must not consume the twenty slots.
	rows := make([]statev2.Session, 0, len(sessions))
	for _, s := range sessions {
		if !s.SourceDeleted && !s.Subagent && s.ParentID == "" {
			rows = append(rows, s)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].UpdatedAt == rows[j].UpdatedAt {
			return rows[i].SessionID < rows[j].SessionID
		}
		return rows[i].UpdatedAt > rows[j].UpdatedAt
	})
	var candidates []state.InitialArchiveSession
	for i, s := range rows {
		if i >= keep && s.UpdatedAt > 0 && s.UpdatedAt < cutoff {
			candidates = append(candidates, state.InitialArchiveSession{ID: s.SessionID, TimeUpdated: s.UpdatedAt})
		}
	}
	candidates, err = idleImports(ctx, adapter, candidates, cutoff)
	if err != nil {
		return err
	}
	platform := string(adapter.ID())
	var guard func() (func(), bool)
	if len(candidates) > 0 {
		// Drain admitted mutations before the final observation. Keep both
		// owner admission and headless event delivery fenced through commit.
		var release func()
		ctx, release = m.d.Store.WorktreeMaintenance(ctx)
		defer release()
		if source, ok := adapter.(platforms.ObservationSource); ok {
			guard = platforms.ObserveChanges(source)
		}
		candidates, err = idleImports(ctx, adapter, candidates, cutoff)
		if err != nil {
			return err
		}
	}
	return m.d.Store.ArchiveInitialIfCurrent(ctx, connection, platform, candidates, guard)
}

func idleImports(ctx context.Context, adapter platforms.Platform, rows []state.InitialArchiveSession, cutoff int64) ([]state.InitialArchiveSession, error) {
	liveState := adapter.LiveStatus
	if reader, ok := adapter.(platforms.SessionObservationReader); ok {
		ids := make([]string, 0, len(rows))
		for _, s := range rows {
			ids = append(ids, s.ID)
		}
		observations, err := reader.SessionObservations(ctx, ids)
		if err != nil {
			return nil, err
		}
		liveState = func(id string) *platforms.LiveState { v := observations[id]; return &v }
	}
	idle := rows[:0]
	for _, s := range rows {
		if live := liveState(s.ID); live != nil && (live.Status == "busy" || live.Status == "waiting" || live.PendingPermission || live.PendingQuestion || live.BackgroundTaskCount > 0 || live.BackgroundServiceCount > 0 || live.LastEventAt.UnixMilli() >= cutoff) {
			continue
		}
		idle = append(idle, s)
	}
	return idle, nil
}
