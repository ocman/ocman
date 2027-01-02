package server

import (
	"context"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/statev2"
)

func TestProjectIndexInvalidatesAfterStoredIngestionWithoutNativeEvents(t *testing.T) {
	s, _ := newSessionsTestServer(t)
	history := storedProjectFixture(t, s)
	s.projects.historyInterval = time.Millisecond
	s.projects.enrich = func(context.Context, []db.ProjectStats) error { return nil }
	add := func(id string) {
		t.Helper()
		if _, err := history.Commit(t.Context(), statev2.Batch{Session: statev2.Session{Key: statev2.Key{InstanceID: "fixture", SessionID: id}, Directory: "/stored"}}); err != nil {
			t.Fatal(err)
		}
	}
	add("first")
	if rows, err := s.hostProjects(t.Context()); err != nil || len(rows) != 1 || rows[0].SessionCount != 1 {
		t.Fatalf("initial projects: %+v %v", rows, err)
	}
	add("second")
	for deadline := time.Now().Add(time.Second); ; {
		rows, err := s.hostProjects(t.Context())
		if err == nil && len(rows) == 1 && rows[0].SessionCount == 2 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("stored ingestion did not invalidate project index: %+v %v", rows, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
