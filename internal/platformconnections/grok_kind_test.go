package platformconnections

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/state"
)

func TestGrokKindMigrationPreservesConnections(t *testing.T) {
	previous := Schema
	previous.Migrations = previous.Migrations[:9] // those before migrateGrokKind
	path := filepath.Join(t.TempDir(), "state.db")
	core, err := state.Open(path, previous)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.SQL().ExecContext(t.Context(), `INSERT INTO platform_connection(id,kind,name,configuration,directory,enabled,legacy_kind,native_directory,default_login)
		VALUES('second','claudecode','Claude','existing','/claude',1,'claudecode','/claude',1),
		      ('first','antigravity','Agy','existing','/agy',0,NULL,'/agy',0);
		INSERT INTO platform_connection_collection(id,onboarding_complete,default_id) VALUES(1,1,'second');
		INSERT INTO platform_connection_session(session_id,connection_id) VALUES('ocm_1','first');
		INSERT INTO platform_connection_setup(id,connection_id,kind,configuration,directory,specific,default_login) VALUES('stp_1','cnx_pending','claudecode','isolated','/pending',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := core.Close(); err != nil {
		t.Fatal(err)
	}
	if core, err = state.Open(path, Schema); err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	got, err := New(core).Read(t.Context())
	if err != nil || got.DefaultID != "second" || len(got.Connections) != 2 || got.Connections[0].ID != "second" ||
		!got.Connections[0].DefaultLogin || got.Connections[1].DefaultLogin {
		t.Fatalf("migration changed connections: %+v %v", got, err)
	}
	var specific, login int
	if err := core.SQL().QueryRowContext(t.Context(), `SELECT specific,default_login FROM platform_connection_setup WHERE id='stp_1'`).Scan(&specific, &login); err != nil || specific != 1 || login != 1 {
		t.Fatalf("migration changed setup policy: %d %d %v", specific, login, err)
	}
	rows, err := core.SQL().QueryContext(t.Context(), `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	violation := rows.Next()
	_ = rows.Close()
	if violation {
		t.Fatal("rebuilt connection table broke dependent foreign keys")
	}
	for _, query := range []string{
		`INSERT INTO platform_connection(id,kind,name,configuration,directory,enabled,native_directory) VALUES('x','grok','G','isolated','/g',0,'/g')`,
		`INSERT INTO platform_connection(id,kind,name,configuration,directory,enabled) VALUES('y','grok','G','existing','/g',0)`,
		`INSERT INTO platform_connection(id,kind,name,configuration,directory,enabled,native_directory) VALUES('z','antigravity','A','existing','/b',0,'/b')`,
		`INSERT INTO platform_connection_setup(id,connection_id,kind,configuration,directory) VALUES('stp_2','cnx_2','grok','isolated','/g')`,
	} {
		if _, err := core.SQL().ExecContext(t.Context(), query); err == nil {
			t.Fatalf("constraint accepted %s", query)
		}
	}
}

func TestGrokConnectionUsesOnlyTheOwnersHome(t *testing.T) {
	s, _ := openStore(t)
	initialize(t, s)
	home := t.TempDir()
	input := Input{Kind: "grok", Name: "Grok", Configuration: "existing", Directory: home, Enabled: true}
	if _, err := s.Create(t.Context(), input); !errors.Is(err, ErrInvalid) {
		t.Fatalf("store without a Grok home accepted Grok: %v", err)
	}
	s.WithGrokDirectory(home)
	for _, invalid := range []Input{
		{Kind: "grok", Name: "Work", Configuration: "isolated", Directory: home},
		{Kind: "grok", Name: "Other", Configuration: "existing", Directory: t.TempDir()},
	} {
		if _, err := s.Create(t.Context(), invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %+v: %v", invalid, err)
		}
	}
	c, err := s.Create(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(t.Context(), input); !errors.Is(err, ErrConfigurationOwned) {
		t.Fatalf("second Grok connection: %v", err)
	}
	if err := s.Remove(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	r, err := s.Reserve(t.Context(), "grok", "existing", home)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := s.SaveReservation(t.Context(), r.ID, "Grok", true); err != nil || again.ID != c.ID || again.Removed {
		t.Fatalf("re-added connection lost its identity: %+v %v", again, err)
	}
}
