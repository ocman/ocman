package server

import (
	"context"
	"fmt"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// Every entry point must agree on the seen, interrupted, resurface and archive
// rules for the same row, and only read-write ones may persist a resurface.
func TestSessionStateRulesAgreeAcrossEntryPoints(t *testing.T) {
	const platform = "r-box:test"
	type want struct {
		seen, archived, unarchived bool
		seenAt                     int64
	}
	archivedAt := func(at int64) func(context.Context, *state.DB) error {
		return func(ctx context.Context, st *state.DB) error { return st.ArchiveSession(ctx, platform, "s1", at) }
	}
	project := func(at int64) func(context.Context, *state.DB) error {
		return func(ctx context.Context, st *state.DB) error {
			_, err := st.SQL().ExecContext(ctx, `INSERT INTO archived_project(remote_id,project_root,archived_at) VALUES('box','/src/repo',?)`, at)
			return err
		}
	}
	seen := func(at int64) func(context.Context, *state.DB) error {
		return func(ctx context.Context, st *state.DB) error { return st.MarkSessionSeen(ctx, platform, "s1", at) }
	}
	setup := func(ctx context.Context, st *state.DB) error {
		_, err := st.SQL().ExecContext(ctx, `INSERT INTO conversation_draft(id,metadata,phase,created_at) VALUES('s1','{}','delivering',1)`)
		return err
	}
	type seeds []func(context.Context, *state.DB) error
	cases := map[string]struct {
		row      db.Session
		seeds    seeds
		activity want // rule "any activity"
		halt     want // rule "after the session halts"
	}{
		"untouched":          {db.Session{Status: db.StatusDone}, nil, want{}, want{}},
		"seen":               {db.Session{Status: db.StatusDone}, seeds{seen(50)}, want{seen: true, seenAt: 50}, want{seen: true, seenAt: 50}},
		"seen, then updated": {db.Session{Status: db.StatusDone}, seeds{seen(49)}, want{seenAt: 49}, want{seenAt: 49}},
		"seen, then crashed": {db.Session{Status: db.StatusInterrupted}, seeds{seen(50)}, want{seenAt: 50}, want{seenAt: 50}},
		"crash seen": {db.Session{Status: db.StatusInterrupted}, seeds{func(ctx context.Context, st *state.DB) error {
			return st.MarkSessionSeen(ctx, platform, "s1", 50, true)
		}}, want{seen: true, seenAt: 50}, want{seen: true, seenAt: 50}},
		"archived":             {db.Session{Status: db.StatusDone}, seeds{archivedAt(50)}, want{archived: true}, want{archived: true}},
		"archived, finished":   {db.Session{Status: db.StatusDone}, seeds{archivedAt(40)}, want{unarchived: true}, want{unarchived: true}},
		"archived, busy":       {db.Session{Status: db.StatusBusy}, seeds{archivedAt(40)}, want{unarchived: true}, want{archived: true}},
		"archived, tasks":      {db.Session{Status: db.StatusDone, BackgroundTaskCount: 1}, seeds{archivedAt(40)}, want{unarchived: true}, want{archived: true}},
		"archived, services":   {db.Session{Status: db.StatusDone, BackgroundTaskCount: 1, BackgroundServiceCount: 1}, seeds{archivedAt(40)}, want{unarchived: true}, want{unarchived: true}},
		"archived, question":   {db.Session{Status: db.StatusBusy, PendingQuestion: true}, seeds{archivedAt(40)}, want{unarchived: true}, want{unarchived: true}},
		"archived, setup":      {db.Session{Status: db.StatusDone}, seeds{archivedAt(40), setup}, want{archived: true}, want{archived: true}},
		"setup asks":           {db.Session{Status: db.StatusDone, PendingPermission: true}, seeds{archivedAt(40), setup}, want{unarchived: true}, want{unarchived: true}},
		"project archived":     {db.Session{Status: db.StatusDone}, seeds{project(50)}, want{archived: true}, want{archived: true}},
		"project, then active": {db.Session{Status: db.StatusDone}, seeds{project(49)}, want{}, want{}},
		"both, session newer":  {db.Session{Status: db.StatusDone}, seeds{archivedAt(40), project(50)}, want{archived: true, unarchived: true}, want{archived: true, unarchived: true}},
		"seen and archived":    {db.Session{Status: db.StatusDone}, seeds{seen(50), archivedAt(50)}, want{seen: true, seenAt: 50, archived: true}, want{seen: true, seenAt: 50, archived: true}},
	}
	entries := map[string]struct {
		writes bool
		apply  func(*Server, *platforms.Registry, db.Session) (db.Session, error)
	}{
		"list":      {true, inPlace((*Server).applySessionState)},
		"read-only": {false, inPlace((*Server).applySessionStateReadOnly)},
		"notify":    {true, inPlace((*Server).applyNotifySessionState)},
		"single": {true, func(s *Server, _ *platforms.Registry, row db.Session) (db.Session, error) {
			err := s.applySingleSessionState(context.Background(), &row)
			return row, err
		}},
		"sidebar": {false, func(s *Server, reg *platforms.Registry, row db.Session) (db.Session, error) {
			reg.Register(newSidebarFlagsRemote(row))
			rows, err := s.sidebarSessionRows(context.Background(), platforms.SidebarQuery{}, true)
			if err != nil || len(rows) != 1 {
				return row, fmt.Errorf("%d sidebar rows: %w", len(rows), err)
			}
			return rows[0], nil
		}},
	}
	for name, tc := range cases {
		for mode, want := range map[string]want{"activity": tc.activity, "halt": tc.halt} {
			for entry, path := range entries {
				t.Run(name+"/"+mode+"/"+entry, func(t *testing.T) {
					s, reg := newSessionsTestServer(t)
					seeds := append(tc.seeds, func(ctx context.Context, st *state.DB) error { return st.SetSetting(ctx, archiveResurfaceKey, mode) })
					for _, seed := range seeds {
						if err := seed(t.Context(), s.stateDB); err != nil {
							t.Fatal(err)
						}
					}
					row := tc.row
					row.ID, row.Platform, row.RemoteID, row.Directory, row.TimeUpdated = "s1", platform, "box", "/src/.worktrees/repo/topic", 50
					before, err := s.stateDB.ArchivedSessions(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					row, err = path.apply(s, reg, row)
					if err != nil {
						t.Fatal(err)
					}
					if row.Seen != want.seen || row.SeenTimeUpdated != want.seenAt || row.Archived != want.archived {
						t.Errorf("seen=%t@%d archived=%t, want %+v", row.Seen, row.SeenTimeUpdated, row.Archived, want)
					}
					after, err := s.stateDB.ArchivedSessions(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					if removed := len(before) - len(after); (removed == 1) != (want.unarchived && path.writes) {
						t.Errorf("removed %d archive markers, want unarchived=%t writes=%t", removed, want.unarchived, path.writes)
					}
				})
			}
		}
	}
}

func inPlace(apply func(*Server, context.Context, []db.Session) error) func(*Server, *platforms.Registry, db.Session) (db.Session, error) {
	return func(s *Server, _ *platforms.Registry, row db.Session) (db.Session, error) {
		rows := []db.Session{row}
		err := apply(s, context.Background(), rows)
		return rows[0], err
	}
}
