package server

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

type refreshedPlatform struct {
	*connectionEventPlatform
	refreshed []string
	err       error
}

func (*refreshedPlatform) MarkSessionDirty(string) {}
func (p *refreshedPlatform) RefreshSession(_ context.Context, id string) error {
	p.refreshed = append(p.refreshed, id)
	return p.err
}

func TestPROutputIncludesSubagents(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := &refreshedPlatform{connectionEventPlatform: &connectionEventPlatform{compactEventPlatform: &compactEventPlatform{fakePlatform: &fakePlatform{PlatformID: "codex"}}, owner: "local", source: "x"}}
	if err := reg.RegisterConnection("cnx_codex", p); err != nil {
		t.Fatal(err)
	}
	tree := []db.Session{{ID: "root", Directory: "/repo"}, {ID: "nested", ParentID: "new", TimeUpdated: 6}, {ID: "old", ParentID: "root", TimeUpdated: 5}, {ID: "new", ParentID: "root", TimeUpdated: 20}, {ID: "broken", ParentID: "root", TimeUpdated: 30}}
	parents := map[string]string{"new": "root", "nested": "new", "agent-created": "creator"}
	p.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		if id == "broken" {
			return nil, errors.New("unreadable")
		}
		return &platforms.SessionDetail{Session: &db.Session{ID: id, ParentID: parents[id], Directory: "/repo", LastTurnCompletedAt: 40}, SessionTree: tree,
			Messages: []db.Message{{TimeCreated: 10}}, Parts: []db.Part{{ID: id, Data: json.RawMessage(`{}`)}}}, nil
	}

	ids := func(id string) (string, []string) {
		t.Helper()
		out, err := s.prOutput(t.Context(), "cnx_codex", id)
		if err != nil || out.Target.Platform != "cnx_codex" || out.Target.Directory != "/repo" || out.Target.RemoteID != "local" || out.CompletedAt.UnixMilli() != 40 {
			t.Fatalf("%s: %+v, %v", id, out, err)
		}
		var read []string
		for _, transcript := range out.Transcripts {
			read = append(read, transcript[0].ID)
		}
		return out.Target.SessionID, read
	}
	for id, want := range map[string]struct {
		target string
		read   []string
	}{
		"root": {"root", []string{"root", "new"}},
		// A subagent can end after its parent's turn was read.
		"new":    {"root", []string{"new"}},
		"nested": {"root", []string{"nested"}},
		// A session an agent started is its own conversation.
		"agent-created": {"agent-created", []string{"agent-created"}},
	} {
		if target, read := ids(id); target != want.target || !slices.Equal(read[:len(want.read)], want.read) {
			t.Errorf("%s: target %s read %v", id, target, read)
		}
	}
	if !slices.Contains(p.refreshed, "root") {
		t.Fatal("read before the turn was stored")
	}
	if _, err := s.prOutput(t.Context(), "cnx_gone", "root"); err == nil {
		t.Fatal("read an unregistered platform")
	}
	p.err = errors.New("not stored")
	if _, err := s.prOutput(t.Context(), "cnx_codex", "root"); err == nil {
		t.Fatal("read an unfinished history")
	}
}

func TestSessionIdleScansForCreatedPRs(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := eventConnection(t, reg, "cnx_expected", "local", "exact")
	id := eventCatalogueRow(t, s, "local", "exact")
	read := make(chan string, 1)
	p.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		select {
		case read <- id:
		default:
		}
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/project"}}, nil
	}
	s.onSessionIdle("claudecode", id)
	select {
	case got := <-read:
		if got != id {
			t.Fatalf("read %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the ended turn was not read")
	}
}

func TestPRToolCallerNamesTheCallingSession(t *testing.T) {
	s, ocman, _, _ := provenanceFixture(t)
	got, err := s.prToolCaller(t.Context(), "opencode", "native-caller")
	if err != nil || got.SessionID != ocman || got.Platform == "" || got.RemoteID != "local" {
		t.Fatalf("caller = %+v, %v", got, err)
	}
	if _, ok := s.registry.Get(platforms.ID(got.Platform)); !ok {
		t.Fatalf("%q is not a registered platform", got.Platform)
	}
	if _, err := s.prToolCaller(t.Context(), "opencode", "unknown"); err == nil {
		t.Fatal("unknown caller resolved")
	}
	s.sessions = nil
	if _, err := s.prToolCaller(t.Context(), "opencode", "native-caller"); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("without sessions: %v", err)
	}
}
