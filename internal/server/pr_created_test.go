package server

import (
	"context"
	"encoding/json"
	"errors"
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

func TestPRTranscriptsIncludeRecentSubagents(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := &refreshedPlatform{connectionEventPlatform: &connectionEventPlatform{compactEventPlatform: &compactEventPlatform{fakePlatform: &fakePlatform{PlatformID: "codex"}}, owner: "local", source: "x"}}
	if err := reg.RegisterConnection("cnx_codex", p); err != nil {
		t.Fatal(err)
	}
	tree := []db.Session{{ID: "root"}, {ID: "old", ParentID: "root", TimeUpdated: 5}, {ID: "new", ParentID: "root", TimeUpdated: 20}, {ID: "broken", ParentID: "root", TimeUpdated: 30}}
	parents := map[string]string{"new": "root", "agent-created": "creator"}
	p.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		if id == "broken" {
			return nil, errors.New("unreadable")
		}
		return &platforms.SessionDetail{Session: &db.Session{ID: id, ParentID: parents[id], Directory: "/repo"}, SessionTree: tree,
			Messages: []db.Message{{TimeCreated: 10}}, Parts: []db.Part{{ID: id, Data: json.RawMessage(`{}`)}}}, nil
	}

	target, transcripts, err := s.prTranscripts(t.Context(), "cnx_codex", "root")
	if err != nil || target.Platform != "cnx_codex" || target.SessionID != "root" || target.Directory != "/repo" || target.RemoteID != "local" {
		t.Fatalf("target = %+v, %v", target, err)
	}
	if len(transcripts) != 2 || transcripts[0][0].ID != "root" || transcripts[1][0].ID != "new" {
		t.Fatalf("transcripts = %+v", transcripts)
	}
	if len(p.refreshed) == 0 || p.refreshed[0] != "root" {
		t.Fatalf("read before the turn was stored: %v", p.refreshed)
	}

	if _, transcripts, err := s.prTranscripts(t.Context(), "cnx_codex", "new"); err != nil || transcripts != nil {
		t.Fatalf("a subagent reported its own PRs: %+v, %v", transcripts, err)
	}
	// A session an agent started is its own conversation.
	if _, transcripts, err := s.prTranscripts(t.Context(), "cnx_codex", "agent-created"); err != nil || len(transcripts) == 0 {
		t.Fatalf("agent-created session skipped: %+v, %v", transcripts, err)
	}
	if _, _, err := s.prTranscripts(t.Context(), "cnx_gone", "root"); err == nil {
		t.Fatal("read an unregistered platform")
	}
	p.err = errors.New("not stored")
	if _, _, err := s.prTranscripts(t.Context(), "cnx_codex", "root"); err == nil {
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
