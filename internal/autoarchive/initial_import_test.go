package autoarchive

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2"
)

type initialPlatform struct {
	platformtest.Fake
	live map[string]*platforms.LiveState
}

func (p *initialPlatform) LiveStatus(id string) *platforms.LiveState { return p.live[id] }

func initialRows(n int, updated int64) []statev2.Session {
	rows := make([]statev2.Session, n)
	for i := range rows {
		// Deliberately oldest first, with deterministic ties.
		rows[i] = statev2.Session{Key: statev2.Key{SessionID: fmt.Sprintf("s%03d", i)}, UpdatedAt: updated + int64(i)}
	}
	return rows
}

type startingPlatform struct {
	platformtest.Fake
	started         bool
	mu              platforms.ObservationMutex
	changeOnRecheck bool
}

func (p *startingPlatform) ObservationLocks() []*platforms.ObservationMutex {
	return []*platforms.ObservationMutex{&p.mu}
}

func (p *startingPlatform) SessionObservations(context.Context, []string) (map[string]platforms.LiveState, error) {
	if !p.started {
		p.started = true // a turn starts just after the idle snapshot
		return nil, nil
	}
	if p.changeOnRecheck {
		p.mu.Lock()
		p.changeOnRecheck = false
		p.mu.Unlock()
		return nil, nil
	}
	return map[string]platforms.LiveState{"s000": {Status: "busy"}}, nil
}

func TestOnboardingLateEventRollsBackReceipt(t *testing.T) {
	store := statetest.Open(t)
	p := &startingPlatform{Fake: platformtest.Fake{PlatformID: "opencode"}, changeOnRecheck: true}
	m := newModule(store, nil, p)
	rows := initialRows(22, daysAgo(2))
	if err := m.InitialImport(t.Context(), "opencode", rows); err == nil {
		t.Fatal("accepted stale live state")
	}
	if archived, err := store.ArchivedSessions(t.Context()); err != nil || len(archived) != 0 {
		t.Fatalf("stale batch committed: %v, %v", archived, err)
	}
	if err := m.InitialImport(t.Context(), "opencode", rows); err != nil {
		t.Fatal(err)
	}
	if archived, err := store.ArchivedSessions(t.Context()); err != nil || len(archived) != 1 {
		t.Fatalf("retry failed: %v, %v", archived, err)
	}
}

func TestOnboardingRechecksActivityBeforeArchive(t *testing.T) {
	store := statetest.Open(t)
	p := &startingPlatform{Fake: platformtest.Fake{PlatformID: "opencode"}}
	m := newModule(store, nil, p)
	choice := daysAgo(1)
	m.d.ImportCutoff = func(context.Context, string) (*int64, error) { return &choice, nil }
	if err := m.InitialImport(t.Context(), "opencode", initialRows(2, daysAgo(2))); err != nil {
		t.Fatal(err)
	}
	archived, err := store.ArchivedSessions(t.Context())
	if _, ok := archived[state.Key{Platform: "opencode", SessionID: "s001"}]; err != nil || !ok || len(archived) != 1 {
		t.Fatalf("expected only the idle session to be archived: %v, %v", archived, err)
	}
}

func TestOnboardingImportHonorsChoiceAndLiveWork(t *testing.T) {
	for _, choice := range []int64{0, daysAgo(1)} {
		store := statetest.Open(t)
		p := &initialPlatform{Fake: platformtest.Fake{PlatformID: "opencode"}, live: map[string]*platforms.LiveState{"s000": {Status: "busy"}, "s001": {PendingQuestion: true}, "s002": {LastEventAt: time.Now()}}}
		m := newModule(store, nil, p)
		m.d.ImportCutoff = func(context.Context, string) (*int64, error) { return &choice, nil }
		rows := initialRows(26, daysAgo(2))
		rows[25].UpdatedAt = time.Now().UnixMilli()
		if err := m.InitialImport(t.Context(), "opencode", rows); err != nil {
			t.Fatal(err)
		}
		archived, err := store.ArchivedSessions(t.Context())
		if err != nil || choice == 0 && len(archived) != 0 || choice > 0 && len(archived) != 22 {
			t.Fatalf("choice=%d archived=%d err=%v", choice, len(archived), err)
		}
	}
}

func TestInitialImportKeepsDayOrTwenty(t *testing.T) {
	for _, tc := range []struct {
		name    string
		n       int
		updated int64
		want    int
	}{
		{"older backlog", 50, daysAgo(3), 30},
		{"small old history", 12, daysAgo(90), 0},
		{"busy day", 50, time.Now().Add(-time.Hour).UnixMilli(), 0},
		{"unknown dates", 50, -100, 0},
		{"empty history", 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := statetest.Open(t)
			p := &initialPlatform{Fake: platformtest.Fake{PlatformID: "opencode"}}
			m := newModule(store, nil, p)
			rows := initialRows(tc.n, tc.updated)
			if err := m.InitialImport(t.Context(), "opencode", rows); err != nil {
				t.Fatal(err)
			}
			archived, err := store.ArchivedSessions(t.Context())
			if err != nil || len(archived) != tc.want {
				t.Fatalf("archives=%v err=%v, want %d", archived, err, tc.want)
			}
			if tc.want > 0 {
				for i, s := range rows {
					_, got := archived[state.Key{Platform: "opencode", SessionID: s.SessionID}]
					if got != (i < tc.n-20) {
						t.Errorf("%s archived=%v", s.SessionID, got)
					}
				}
			}
		})
	}
}

func TestInitialImportMixedHistoryAndProtectedSessions(t *testing.T) {
	store := statetest.Open(t)
	p := &initialPlatform{Fake: platformtest.Fake{PlatformID: "claude"}, live: map[string]*platforms.LiveState{
		"s000": {Status: "busy"}, "s001": {Status: "waiting"},
		"s002": {PendingPermission: true}, "s003": {PendingQuestion: true},
		"s004": {BackgroundTaskCount: 1}, "s005": {BackgroundServiceCount: 1},
	}}
	m := newModule(store, nil, p)
	rows := initialRows(40, daysAgo(4))
	// These very recent hidden rows must not displace visible sessions.
	rows = append(rows, statev2.Session{Key: statev2.Key{SessionID: "child"}, ParentID: "s000", UpdatedAt: time.Now().UnixMilli()},
		statev2.Session{Key: statev2.Key{SessionID: "helper"}, Subagent: true, UpdatedAt: time.Now().UnixMilli()},
		statev2.Session{Key: statev2.Key{SessionID: "deleted"}, SourceDeleted: true, UpdatedAt: time.Now().UnixMilli()})
	rows[19].UpdatedAt = time.Now().Add(-time.Hour).UnixMilli()
	if err := store.PinSession(t.Context(), "claude", "s006"); err != nil {
		t.Fatal(err)
	}
	if err := store.UnarchiveSession(t.Context(), "claude", "s007"); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Hour).UnixMilli()
	if err := store.SnoozeSession(t.Context(), "claude", "s008", until); err != nil {
		t.Fatal(err)
	}
	if err := m.InitialImport(t.Context(), "claude", rows); err != nil {
		t.Fatal(err)
	}
	archived, err := store.ArchivedSessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"s000", "s001", "s002", "s003", "s004", "s005", "s006", "s007", "s019", "child", "helper", "deleted", "s039"} {
		if _, ok := archived[state.Key{Platform: "claude", SessionID: id}]; ok {
			t.Errorf("protected %s archived", id)
		}
	}
	snoozed, err := store.SnoozedSessions(t.Context())
	if err != nil || snoozed[state.Key{Platform: "claude", SessionID: "s008"}] != until {
		t.Fatal("snooze replaced", err)
	}
	if _, ok := archived[state.Key{Platform: "claude", SessionID: "s009"}]; !ok {
		t.Fatal("old session not archived")
	}
	// Reconstruct the module and restore an archive. Neither a new source nor
	// a retry for the same host/platform may undo the user's restore.
	if err := store.UnarchiveSession(t.Context(), "claude", "s009"); err != nil {
		t.Fatal(err)
	}
	m = newModule(store, nil, p)
	if err := m.InitialImport(t.Context(), "claude", rows); err != nil {
		t.Fatal(err)
	}
	archived, _ = store.ArchivedSessions(t.Context())
	if _, ok := archived[state.Key{Platform: "claude", SessionID: "s009"}]; ok {
		t.Fatal("cleanup repeated")
	}
}

func TestInitialImportFailuresAndDisabled(t *testing.T) {
	store := statetest.Open(t)
	p := &initialPlatform{Fake: platformtest.Fake{PlatformID: "codex"}}
	m := newModule(store, nil, p)
	rows := initialRows(30, daysAgo(3))
	if err := m.InitialImport(t.Context(), "missing", rows); err == nil {
		t.Fatal("missing platform accepted")
	}
	if err := m.SetSettings(t.Context(), Settings{Enabled: false, TTLDays: 7}); err != nil {
		t.Fatal(err)
	}
	if err := m.InitialImport(t.Context(), "codex", rows); err != nil {
		t.Fatal(err)
	}
	if err := m.SetSettings(t.Context(), Settings{Enabled: true, TTLDays: 7}); err != nil {
		t.Fatal(err)
	}
	if err := m.InitialImport(t.Context(), "codex", rows); err != nil {
		t.Fatal(err)
	}
	archives, _ := store.ArchivedSessions(t.Context())
	if len(archives) != 0 {
		t.Fatal("disabled cleanup ran later")
	}
	if err := NewModule(Deps{}).InitialImport(t.Context(), "codex", rows); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSetting(t.Context(), settingKey, "invalid"); err != nil {
		t.Fatal(err)
	}
	if err := m.InitialImport(t.Context(), "codex", rows); err == nil {
		t.Fatal("bad settings ignored")
	}
}

func TestDailyArchiveWaitsForImportAndPreservesFirstDay(t *testing.T) {
	store := statetest.Open(t)
	sessions, projects := 0, 0
	p := &archivePlatform{id: "opencode", inactive: func(context.Context) ([]db.SessionArchiveCandidate, error) {
		sessions++
		return nil, nil
	}}
	m := newModule(store, nil, p)
	m.d.Entries = func() []platforms.RegistryEntry {
		return []platforms.RegistryEntry{{Key: "cnx_work", Platform: p}}
	}
	m.d.Local = func() hostsvc.Host { projects++; return &projectHost{} }
	ready := false
	m.d.SessionReady = func(key string) bool { return key != "cnx_work" || ready }
	check := func(stage string, want int) {
		t.Helper()
		m.ArchiveSessions(t.Context())
		m.ArchiveProjects(t.Context())
		if sessions != want || projects != want {
			t.Fatalf("%s: session scans=%d, project scans=%d; want %d each", stage, sessions, projects, want)
		}
	}
	check("partial import", 0)
	ready = true
	if err := store.ArchiveInitialConnectionSessions(t.Context(), "cnx_work", "opencode", nil); err != nil {
		t.Fatal(err)
	}
	check("recent connection receipt", 0)
	if err := store.SetSetting(t.Context(), "initial_import_archive/cnx_work", "bad"); err != nil {
		t.Fatal(err)
	}
	check("invalid connection receipt", 0)
	if err := store.SetSetting(t.Context(), "initial_import_archive/cnx_work", "1"); err != nil {
		t.Fatal(err)
	}
	check("expired connection receipt", 1)
}
