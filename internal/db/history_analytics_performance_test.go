package db

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/statev2"
)

func historyPerformanceStore(t *testing.T) (string, *statev2.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "history.db")
	store, err := statev2.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.RegisterInstance(t.Context(), statev2.Instance{ID: "one", OwnerID: "owner", Platform: "p", SourceKey: "local"}); err != nil {
		t.Fatal(err)
	}
	addHistoryPerformanceSession(t, store, "first")
	return path, store
}

func addHistoryPerformanceSession(t *testing.T, store *statev2.DB, id string) {
	t.Helper()
	if _, err := store.Commit(t.Context(), statev2.Batch{
		Session:  statev2.Session{Key: statev2.Key{InstanceID: "one", SessionID: id}},
		Messages: []statev2.Message{{ID: "message-" + id, Role: "assistant", CreatedAt: 1}},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryScopeDetectsLaterCollisionsAndPurgeRepair(t *testing.T) {
	for _, collision := range []string{"session", "message"} {
		t.Run(collision, func(t *testing.T) {
			path, store := historyPerformanceStore(t)
			if err := store.RegisterInstance(t.Context(), statev2.Instance{ID: "two", OwnerID: "owner", Platform: "p", SourceKey: "other"}); err != nil {
				t.Fatal(err)
			}
			reader, err := OpenHistoryAnalytics(path, []string{"one", "two"})
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			if err := reader.checkHistoryScope(t.Context()); err != nil {
				t.Fatal(err)
			}
			sessionID, messageID := "other-session", "other-message"
			if collision == "session" {
				sessionID = "first"
			} else {
				messageID = "message-first"
			}
			key := statev2.Key{InstanceID: "two", SessionID: sessionID}
			if _, err := store.Commit(t.Context(), statev2.Batch{Session: statev2.Session{Key: key}, Messages: []statev2.Message{{ID: messageID, Role: "user"}}}); err != nil {
				t.Fatal(err)
			}
			check := func() {
				t.Helper()
				err := reader.checkHistoryScope(t.Context())
				if collision == "session" {
					if err == nil || !strings.Contains(err.Error(), "session IDs collide") {
						t.Fatalf("missed later session collision: %v", err)
					}
				} else if err != nil {
					t.Fatalf("session-local message ID blocked scope: %v", err)
				}
			}
			for range 2 {
				check()
			}
			if _, err := store.Commit(t.Context(), statev2.Batch{Session: statev2.Session{Key: key, SourceDeleted: true}, ExpectedRevision: 1}); err != nil {
				t.Fatal(err)
			}
			if err := reader.checkHistoryScope(t.Context()); err != nil {
				t.Fatalf("hidden source blocked active scope: %v", err)
			}
			if _, err := store.Commit(t.Context(), statev2.Batch{Session: statev2.Session{Key: key}, ExpectedRevision: 2}); err != nil {
				t.Fatal(err)
			}
			check()
		})
	}
}

func TestHistoryScopeReusesValidationUntilHistoryChanges(t *testing.T) {
	path, store := historyPerformanceStore(t)
	reader, err := OpenHistoryAnalytics(path, []string{"one", "two"})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	reader.db.SetMaxOpenConns(1)
	if err := reader.checkHistoryScope(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Make any repeated full scan observable without wall-clock assertions.
	if _, err := reader.db.Exec(`DROP VIEW session; CREATE TEMP VIEW session AS SELECT json('invalid') AS id`); err != nil {
		t.Fatal(err)
	}
	if err := reader.checkHistoryScope(t.Context()); err != nil {
		t.Fatalf("rescanned unchanged history: %v", err)
	}
	if err := store.RegisterInstance(t.Context(), statev2.Instance{ID: "two", OwnerID: "owner", Platform: "p", SourceKey: "other"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Commit(t.Context(), statev2.Batch{Session: statev2.Session{Key: statev2.Key{InstanceID: "two", SessionID: "first"}}}); err != nil {
		t.Fatal(err)
	}
	if err := reader.checkHistoryScope(t.Context()); err == nil {
		t.Fatal("did not revalidate changed history")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := reader.checkHistoryScope(ctx); err == nil {
		t.Fatal("ignored cancellation")
	}
}
