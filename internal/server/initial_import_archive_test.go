package server

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

type initialImportPlatform struct{ fakePlatform }

type cleanupImportConnection struct {
	initialImportPlatform
	source string
}

func (p *cleanupImportConnection) HistoryIdentity(context.Context) (platforms.HistoryIdentity, error) {
	return platforms.HistoryIdentity{Platform: "codex", SourceKey: p.source}, nil
}

func (p *cleanupImportConnection) HistoryInventory(context.Context) ([]db.HistoryEntry, error) {
	entries := make([]db.HistoryEntry, 21)
	for i := range entries {
		entries[i] = db.HistoryEntry{ID: fmt.Sprintf("%s-%02d", p.source, i), Version: "1"}
	}
	return entries, nil
}

func (p *cleanupImportConnection) WorktreeSessions(context.Context) ([]db.Session, error) {
	return nil, errors.New("cleanup must read ocman's database")
}

// cleanupBlockers returns why sweeps so far could not read an owner's sessions.
func cleanupBlockers(hook *logtest.Hook) map[string]string {
	blockers := map[string]string{}
	for _, entry := range hook.AllEntries() {
		if entry.Message == "worktree cleanup inventory blocked" {
			blockers[entry.Data["platform"].(string)] = entry.Data["reason_code"].(string)
		}
	}
	return blockers
}

func TestWorktreeCleanupUsesConnectionImportReadiness(t *testing.T) {
	core := statetest.Open(t, ModuleSchemas()...)
	history, err := statev2.Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer history.Close()
	registry := platforms.NewRegistry()
	connections := map[platforms.ID]*cleanupImportConnection{}
	for _, key := range []platforms.ID{"cnx_personal", "cnx_work"} {
		p := &cleanupImportConnection{source: string(key)}
		p.PlatformID = "codex"
		if err := registry.RegisterConnection(key, p); err != nil {
			t.Fatal(err)
		}
		connections[key] = p
	}
	s := New(nil, core, "127.0.0.1:0", registry, nil).WithConversationHistory(history, "owner")
	cleanup := s.worktreeCleanupModule()
	hook := logtest.NewGlobal()
	if err := cleanup.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	blockers := cleanupBlockers(hook)
	for key := range connections {
		if blockers[string(key)] != "initial_import_pending" {
			t.Fatalf("%s: swept before import completed: %v", key, blockers)
		}
	}
	hook.Reset()
	if err := s.taskManager().Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer s.taskManager().Stop()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.historyIngest.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(10 * time.Second); ; {
		if s.historyIngest.InitialImportReady("cnx_personal") && s.historyIngest.InitialImportReady("cnx_work") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("connection imports never completed")
		}
		time.Sleep(time.Millisecond)
	}
	if err := cleanup.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if blockers := cleanupBlockers(hook); len(blockers) != 0 {
		t.Errorf("still blocked after import: %v", blockers)
	}
	archives, err := core.ArchivedSessions(t.Context())
	if err != nil || len(archives) != len(connections) {
		t.Fatalf("expected one initial archive per connection: %v, %v", archives, err)
	}
	for key := range archives {
		if key.Platform != "codex" {
			t.Errorf("archive used routing key rather than native state namespace: %v", key)
		}
	}
}

func (*initialImportPlatform) HistoryIdentity(context.Context) (platforms.HistoryIdentity, error) {
	return platforms.HistoryIdentity{Platform: "test", SourceKey: "initial"}, nil
}

func (*initialImportPlatform) HistoryInventory(context.Context) ([]db.HistoryEntry, error) {
	var entries []db.HistoryEntry
	for i := range 25 {
		entries = append(entries, db.HistoryEntry{ID: fmt.Sprintf("session-%02d", i), Version: "1"})
	}
	return entries, nil
}

func (*initialImportPlatform) HistorySnapshot(_ context.Context, id string) (*db.HistorySnapshot, error) {
	return &db.HistorySnapshot{Session: db.Session{ID: id, TimeUpdated: time.Now().Add(-30 * 24 * time.Hour).UnixMilli()}, Version: "1"}, nil
}

func TestInitialImportArchiveServerWiring(t *testing.T) {
	core := statetest.Open(t, ModuleSchemas()...)
	history, err := statev2.Open(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer history.Close()
	registry := platforms.NewRegistry()
	registry.Register(&initialImportPlatform{fakePlatform: fakePlatform{PlatformID: "test"}})
	s := New(nil, core, "127.0.0.1:0", registry, nil).WithConversationHistory(history, "owner")
	if err := s.taskManager().Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer s.taskManager().Stop()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.historyIngest.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(10 * time.Second); !s.historyIngest.InitialImportReady("test"); {
		if time.Now().After(deadline) {
			t.Fatal("import never completed")
		}
		time.Sleep(time.Millisecond)
	}
	archives, err := core.ArchivedSessions(t.Context())
	if err != nil || len(archives) != 5 {
		t.Fatalf("archives=%v err=%v", archives, err)
	}
	var restored state.Key
	for key := range archives {
		restored = key
		break
	}
	if err := core.UnarchiveSession(t.Context(), restored.Platform, restored.SessionID); err != nil {
		t.Fatal(err)
	}
	// The ordinary startup sweep must not immediately undo the keep-twenty
	// selection, even though every imported conversation is a month old.
	s.autoArchiveModule().ArchiveSessions(t.Context())
	archives, err = core.ArchivedSessions(t.Context())
	if err != nil || len(archives) != 4 {
		t.Fatalf("startup sweep changed initial selection: %v %v", archives, err)
	}
}
