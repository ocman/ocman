package server

import (
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"testing"
)

func switchedArchiveFixture(t *testing.T) *Server {
	t.Helper()
	s, reg := newSessionsTestServer(t)
	reg.Register(&fakePlatform{PlatformID: "old", Inactive: []db.SessionArchiveCandidate{{ID: "root", TimeUpdated: 100}}})
	reg.Register(&fakePlatform{PlatformID: "new", Inactive: []db.SessionArchiveCandidate{{ID: "active", TimeUpdated: 200}}, SessionFn: func(id string) (*platforms.SessionDetail, error) {
		if id != "active" {
			return nil, platforms.ErrNotFound
		}
		return &platforms.SessionDetail{Session: &db.Session{ID: id, TimeUpdated: 200, Status: db.StatusBusy}}, nil
	}})
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES('root',0,'root','old',0,1),('root',1,'active','new',0,NULL)`); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSwitchedAutoArchive(t *testing.T) {
	s := switchedArchiveFixture(t)
	ctx := t.Context()
	if err := s.stateDB.ArchiveSession(ctx, "old", "root", 100); err != nil {
		t.Fatal(err)
	}
	s.autoArchiveModule().ArchiveSessions(ctx)
	rows, err := s.stateDB.ArchivedSessions(ctx)
	if err != nil || len(rows) != 1 || rows[state.Key{Platform: "old", SessionID: "root"}] != 200 {
		t.Fatal(rows, err)
	}
}

func TestSwitchedDeferredArchive(t *testing.T) {
	for _, restore := range []bool{false, true} {
		s := switchedArchiveFixture(t)
		svc := sessionMCPService{s}
		ctx := t.Context()
		result, err := svc.SetSessionArchived(ctx, "new", "active", true)
		if err != nil || !result.Deferred {
			t.Fatal(result, err)
		}
		if restore {
			if err := s.setSessionArchived(ctx, "old", "root", 200, false); err != nil {
				t.Fatal(err)
			}
		}
		if applied, err := s.applyPendingArchive(ctx, "old", "root"); err != nil || applied {
			t.Fatal("retired idle claimed archive", err)
		}
		if applied, err := s.applyPendingArchive(ctx, "new", "active"); err != nil || applied == restore {
			t.Errorf("restore=%v applied=%v err=%v", restore, applied, err)
		}
		rows, err := s.stateDB.ArchivedSessions(ctx)
		if err != nil || (rows[state.Key{Platform: "old", SessionID: "root"}] > 0) == restore || rows[state.Key{Platform: "new", SessionID: "active"}] > 0 {
			t.Errorf("restore=%v rows=%v err=%v", restore, rows, err)
		}
	}
}
