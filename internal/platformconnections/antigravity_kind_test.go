package platformconnections

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/state"
)

func TestAntigravityKindMigrationPreservesConnections(t *testing.T) {
	previous := Schema
	previous.Migrations = previous.Migrations[:len(previous.Migrations)-1]
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := state.Open(path, previous)
	if err != nil {
		t.Fatal(err)
	}
	claude, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL().ExecContext(t.Context(), `INSERT INTO platform_connection(id,kind,name,configuration,directory,enabled,legacy_kind,native_directory)
		VALUES('second','codex','Codex','existing','/legacy',1,'codex','/legacy'),
		      ('first','claudecode','Claude','isolated',?,0,NULL,?);
		INSERT INTO platform_connection_collection(id,onboarding_complete,default_id) VALUES(1,1,'second');
		INSERT INTO platform_connection_source(kind,source_key,connection_id) VALUES('codex','codex-source','second');
		INSERT INTO platform_connection_session(session_id,connection_id) VALUES('ocm_1','first');
		INSERT INTO platform_connection_setup(id,connection_id,kind,configuration,directory) VALUES('stp_1','cnx_pending','codex','isolated','/pending')`, claude, claude); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = state.Open(path, Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db)
	collection, err := s.Read(t.Context())
	if err != nil || collection.DefaultID != "second" || len(collection.Connections) != 2 ||
		collection.Connections[0].ID != "second" || collection.Connections[1].ID != "first" {
		t.Fatalf("migration changed connections or their order: %+v %v", collection, err)
	}
	if r, err := s.Reservation(t.Context(), "stp_1"); err != nil || r.Status != "pending" || r.Directory != "/pending" {
		t.Fatalf("migration changed setup receipt: %+v %v", r, err)
	}
	rows, err := db.SQL().QueryContext(t.Context(), `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	violation := rows.Next()
	_ = rows.Close()
	if violation {
		t.Fatal("rebuilt connection table broke dependent foreign keys")
	}
	if _, err := s.Create(t.Context(), Input{Kind: "claudecode", Name: "Alias", Configuration: "isolated", Directory: claude}); !errors.Is(err, ErrConfigurationOwned) {
		t.Fatalf("native ownership index lost: %v", err)
	}
	for _, query := range []string{
		`INSERT INTO platform_connection(id,kind,name,configuration,directory,enabled) VALUES('x','antigravity','A','isolated','/a',0)`,
		`INSERT INTO platform_connection(id,kind,name,configuration,directory,enabled) VALUES('y','antigravity','A','existing','/a',0)`,
		`INSERT INTO platform_connection_setup(id,connection_id,kind,configuration,directory) VALUES('stp_2','cnx_2','antigravity','isolated','/a')`,
		`INSERT INTO platform_connection_setup(id,connection_id,kind,configuration,directory) VALUES('stp_3','cnx_3','unknown','existing','/a')`,
	} {
		if _, err := db.SQL().ExecContext(t.Context(), query); err == nil {
			t.Fatalf("constraint accepted %s", query)
		}
	}
	if _, err := db.SQL().ExecContext(t.Context(), `INSERT INTO platform_connection_setup(id,connection_id,kind,configuration,directory) VALUES('stp_4','cnx_4','antigravity','existing','/a')`); err != nil {
		t.Fatalf("setup rejected Antigravity: %v", err)
	}
}

func TestAntigravityConnectionsReuseOnlyTheNativeStore(t *testing.T) {
	s, _ := openStore(t)
	initialize(t, s)
	native := t.TempDir()
	existing := Input{Kind: "antigravity", Name: "Antigravity", Configuration: "existing", Directory: native, Enabled: true}
	if _, err := s.Create(t.Context(), existing); !errors.Is(err, ErrInvalid) {
		t.Fatalf("store without a native directory accepted Antigravity: %v", err)
	}
	s.WithAntigravityDirectory(native)
	for _, invalid := range []Input{
		{Kind: "antigravity", Name: "Work", Configuration: "isolated", Directory: native},
		{Kind: "antigravity", Name: "Other", Configuration: "existing", Directory: t.TempDir()},
	} {
		if _, err := s.Create(t.Context(), invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %+v: %v", invalid, err)
		}
		if _, err := s.Reserve(t.Context(), invalid.Kind, invalid.Configuration, invalid.Directory); !errors.Is(err, ErrInvalid) {
			t.Fatalf("reserved %+v: %v", invalid, err)
		}
	}
	r, err := s.Reserve(t.Context(), "antigravity", "existing", native)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.SaveReservation(t.Context(), r.ID, "Antigravity", true)
	if err != nil || c.Kind != "antigravity" || c.Configuration != "existing" || c.Directory != native {
		t.Fatalf("save: %+v %v", c, err)
	}
	if _, err := s.Create(t.Context(), existing); !errors.Is(err, ErrConfigurationOwned) {
		t.Fatalf("second connection shared the native store: %v", err)
	}
}

func TestAntigravityLegacySeedRequiresTheNativeStore(t *testing.T) {
	s, _ := openStore(t)
	if _, err := s.Initialize(t.Context(), Seed{ExistingInstallation: true, Connections: []Input{{Kind: "antigravity", Name: "Antigravity", Configuration: "existing"}}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unbound Antigravity seed accepted: %v", err)
	}
}

func TestRemovedAntigravityConnectionCanBeAddedAgain(t *testing.T) {
	s, _ := openStore(t)
	initialize(t, s)
	native := t.TempDir()
	s.WithAntigravityDirectory(native)
	first, err := s.Reserve(t.Context(), "antigravity", "existing", native)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.SaveReservation(t.Context(), first.ID, "Antigravity", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.BindSource(t.Context(), c.ID, "antigravity", "antigravity-stores:source"); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	again, err := s.Reserve(t.Context(), "antigravity", "existing", native)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		restored, err := s.SaveReservation(t.Context(), again.ID, "Agy", false)
		if err != nil || restored.ID != c.ID || restored.Removed || restored.Enabled || restored.Name != "Agy" || restored.Directory != native {
			t.Fatalf("re-add: %+v %v", restored, err)
		}
	}
	// The machine sign-in and its deterministic history source are the same
	// account, so the retained identity and source binding are restored.
	if bound, err := s.SourceConnection(t.Context(), "antigravity", "antigravity-stores:source"); err != nil || bound != c.ID {
		t.Fatalf("source binding: %q %v", bound, err)
	}
	collection, err := s.Read(t.Context())
	if err != nil || len(collection.Connections) != 1 || collection.Connections[0].ID != c.ID {
		t.Fatalf("collection: %+v %v", collection, err)
	}
	if _, err := s.SaveReservation(t.Context(), first.ID, "Old receipt", true); err == nil {
		t.Fatal("superseded receipt saved a connection")
	}
}

func TestAntigravityPathChangeKeepsOneConnectionIdentity(t *testing.T) {
	s, _ := openStore(t)
	initialize(t, s)
	old := t.TempDir()
	s.WithAntigravityDirectory(old)
	r, err := s.Reserve(t.Context(), "antigravity", "existing", old)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.SaveReservation(t.Context(), r.ID, "Antigravity", true)
	if err != nil {
		t.Fatal(err)
	}
	// The owner moves the standalone store. Ocman's private execution runtime
	// is the same, so a second identity would split its managed sessions.
	moved := t.TempDir()
	s.WithAntigravityDirectory(moved)
	if _, err := s.Create(t.Context(), Input{Kind: "antigravity", Name: "Second", Configuration: "existing", Directory: moved, Enabled: true}); !errors.Is(err, ErrConfigurationOwned) {
		t.Fatalf("second Antigravity connection created: %v", err)
	}
	second, err := s.Reserve(t.Context(), "antigravity", "existing", moved)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveReservation(t.Context(), second.ID, "Second", true); !errors.Is(err, ErrConfigurationOwned) {
		t.Fatalf("second Antigravity setup saved: %v", err)
	}
	if err := s.Remove(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	again, err := s.Reserve(t.Context(), "antigravity", "existing", moved)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := s.SaveReservation(t.Context(), again.ID, "Moved", true)
	if err != nil || restored.ID != c.ID || restored.Directory != moved || restored.Removed {
		t.Fatalf("re-add after a path change: %+v %v", restored, err)
	}
	if got, err := s.Get(t.Context(), c.ID); err != nil || got.Directory != moved {
		t.Fatalf("restored connection kept the obsolete path: %+v %v", got, err)
	}
}

func TestPendingAntigravitySetupFailsAfterOwnerPathChange(t *testing.T) {
	s, _ := openStore(t)
	initialize(t, s)
	old := t.TempDir()
	s.WithAntigravityDirectory(old)
	r, err := s.Reserve(t.Context(), "antigravity", "existing", old)
	if err != nil {
		t.Fatal(err)
	}
	s.WithAntigravityDirectory(t.TempDir())
	if _, err := s.SaveReservation(t.Context(), r.ID, "Antigravity", true); !errors.Is(err, ErrSetupStale) {
		t.Fatalf("stale receipt saved the obsolete path: %v", err)
	}
	collection, err := s.Read(t.Context())
	if err != nil || len(collection.Connections) != 0 {
		t.Fatalf("stale receipt created a connection: %+v %v", collection, err)
	}

	// A receipt saved under the old policy stays idempotent.
	s.WithAntigravityDirectory(old)
	saved, err := s.Reserve(t.Context(), "antigravity", "existing", old)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.SaveReservation(t.Context(), saved.ID, "Antigravity", true)
	if err != nil {
		t.Fatal(err)
	}
	s.WithAntigravityDirectory(t.TempDir())
	if again, err := s.SaveReservation(t.Context(), saved.ID, "Antigravity", true); err != nil || again.ID != c.ID {
		t.Fatalf("saved receipt retry: %+v %v", again, err)
	}
}
