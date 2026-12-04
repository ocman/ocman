package state

import (
	"database/sql"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"testing"
)

// overlayFixture seeds routine rows for the FK and inserts run/attempt rows
// with explicit created_at and insertion order so precedence is exact.
func overlayFixture(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, id := range []string{"rt-1", "rt-2"} {
		if _, err := db.Exec(`INSERT INTO routine (id,name,prompt,directory,remote_id,schedule_kind,schedule_config_json,enabled,created_at,updated_at)
			VALUES(?,?, 'p','/d','local','none','{}',1,1,1)`, id, id); err != nil {
			t.Fatal(err)
		}
	}
	runs := []struct{ id, routineID, mode, platform, sessionID string; createdAt, occurrence int64 }{
		{"run-old", "rt-1", "new", "opencode", "s1", 5, 901},
		{"run-new", "rt-2", "reuse", "opencode", "s1", 9, 902}, // newest wins on s1
		{"run-existing", "rt-1", "existing", "opencode", "s2", 7, 903}, // prompted session: never tagged
		{"run-nosession", "rt-1", "new", "", "", 7, 904}, // unlinked: never tagged
		{"run-claude", "rt-1", "new", "claude", "s1", 7, 905},
		{"run-tie-a", "rt-1", "new", "opencode", "s3", 11, 906}, // created_at tie, first inserted
		{"run-tie-b", "rt-2", "new", "opencode", "s3", 11, 907}, // tie goes to the later insertion
		{"run-unprobed", "rt-1", "new", "opencode", "unprobed", 8, 908},
	}
	for _, run := range runs {
		if _, err := db.Exec(`INSERT INTO routine_run (id,routine_id,routine_updated_at,routine_name,prompt,directory,remote_id,trigger,state,occurrence_at,created_at,platform,session_id,session_mode)
			VALUES(?,?,1,'n','p','/d','local','manual','success',?,?,?, ?,?)`,
			run.id, run.routineID, run.occurrence, run.createdAt, run.platform, run.sessionID, run.mode); err != nil {
			t.Fatal(err)
		}
	}
	attempts := []struct{ id, platform, sessionID string; createdAt int64 }{
		{"at-old", "opencode", "s1", 5},
		{"at-new", "opencode", "s1", 9}, // newest wins on s1
		{"at-claude", "claude", "s1", 7},
		{"at-tie-a", "opencode", "s3", 12}, // created_at tie, lower id
		{"at-tie-b", "opencode", "s3", 12}, // tie goes to the higher id
		{"at-unprobed", "opencode", "unprobed", 8},
	}
	for _, at := range attempts {
		if _, err := db.Exec(`INSERT INTO factory_attempt (id,epic_id,work_item_id,sequence,phase,session_platform,session_id,frozen_policy_json,created_at,updated_at)
			VALUES(?,?,?,1,'active',?,?,'{}',?,1)`, at.id, at.id, at.id, at.platform, at.sessionID, at.createdAt); err != nil {
			t.Fatal(err)
		}
	}
	// A prepared attempt without a session must never enter the overlay.
	if _, err := db.Exec(`INSERT INTO factory_attempt (id,epic_id,work_item_id,sequence,phase,frozen_policy_json,created_at,updated_at)
		VALUES('at-prepared','ep','w-prepared',1,'active','{}',6,1)`); err != nil {
		t.Fatal(err)
	}
}

var overlayProbeKeys = []Key{
	{Platform: "opencode", SessionID: "s1"},
	{Platform: "opencode", SessionID: "s1"}, // duplicate probe must be idempotent
	{Platform: "claude", SessionID: "s1"},
	{Platform: "opencode", SessionID: "s2"},
	{Platform: "opencode", SessionID: "s3"},
	{Platform: "opencode", SessionID: "nope"},
	{Platform: "claude", SessionID: "nope"},
}

func TestRoutineOverlayBoundedMatchesFullMap(t *testing.T) {
	d := openTestStateDB(t)
	overlayFixture(t, d.db)
	full, err := d.RoutineSessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	bounded, err := d.RoutineSessionsFor(t.Context(), overlayProbeKeys)
	if err != nil {
		t.Fatal(err)
	}
	assertOverlayParity(t, "routine", full, bounded)
	// Precedence and exclusions, spelled out for the fixture.
	want := map[Key]string{
		{Platform: "opencode", SessionID: "s1"}: "rt-2", // newest created_at wins
		{Platform: "claude", SessionID: "s1"}:   "rt-1", // platform variants are separate keys
		{Platform: "opencode", SessionID: "s3"}: "rt-2", // created_at tie: later insertion wins
	}
	if !maps.Equal(bounded, want) {
		t.Fatalf("bounded routine overlay = %v, want %v", bounded, want)
	}
	if full[Key{Platform: "opencode", SessionID: "unprobed"}] != "rt-1" {
		t.Fatal("full map lost an entry the bounded read must still omit only because it was not probed")
	}
	if len(bounded) != len(want) {
		t.Fatalf("bounded map returned unprobed keys: %v", bounded)
	}
	if empty, err := d.RoutineSessionsFor(t.Context(), nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty probe = %v, %v", empty, err)
	}
}

func TestFactoryOverlayBoundedMatchesFullMap(t *testing.T) {
	d := openTestStateDB(t)
	overlayFixture(t, d.db)
	full, err := d.FactorySessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	bounded, err := d.FactorySessionsFor(t.Context(), overlayProbeKeys)
	if err != nil {
		t.Fatal(err)
	}
	assertOverlayParity(t, "factory", full, bounded)
	want := map[Key]string{
		{Platform: "opencode", SessionID: "s1"}: "at-new", // newest created_at wins
		{Platform: "claude", SessionID: "s1"}:   "at-claude",
		{Platform: "opencode", SessionID: "s3"}: "at-tie-b", // created_at tie: higher id wins
	}
	if !maps.Equal(bounded, want) {
		t.Fatalf("bounded factory overlay = %v, want %v", bounded, want)
	}
	if full[Key{Platform: "opencode", SessionID: "unprobed"}] != "at-unprobed" {
		t.Fatal("full map lost an entry the bounded read must still omit only because it was not probed")
	}
	if _, ok := full[Key{}]; ok {
		t.Fatal("prepared attempt without a session entered the overlay")
	}
	if empty, err := d.FactorySessionsFor(t.Context(), nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty probe = %v, %v", empty, err)
	}
}

// assertOverlayParity requires the bounded map to equal the full map
// restricted to the probe keys, with nothing extra.
func assertOverlayParity(t *testing.T, kind string, full, bounded map[Key]string) {
	t.Helper()
	for _, key := range overlayProbeKeys {
		if bounded[key] != full[key] {
			t.Errorf("%s overlay: %v bounded = %q, full = %q", kind, key, bounded[key], full[key])
		}
	}
}

func TestSessionOverlayForRejectsClosedStore(t *testing.T) {
	d := openTestStateDB(t)
	_ = d.Close()
	if _, err := d.RoutineSessionsFor(t.Context(), []Key{{Platform: "p", SessionID: "s"}}); err == nil {
		t.Fatal("bounded routine overlay accepted a read on a closed store")
	}
	if _, err := d.FactorySessionsFor(t.Context(), []Key{{Platform: "p", SessionID: "s"}}); err == nil {
		t.Fatal("bounded factory overlay accepted a read on a closed store")
	}
}

// assertSessionOverlayPlans runs the PRODUCTION SQL of every overlay read and
// requires an index-backed plan: the bounded queries seek each identity and
// stop at one row, with no sort anywhere, and the full-map queries read the
// overlay index instead of the table.
func assertSessionOverlayPlans(t *testing.T, db *sql.DB) {
	t.Helper()
	keys := `[{"Platform":"opencode","SessionID":"s"}]`
	for _, tt := range []struct{ name, query string; wants []string; args []any }{
		{"routine-full", routineSessionsSQL, []string{"SCAN routine_run USING INDEX routine_run_session_overlay_idx"}, nil},
		{"routine-page", routineSessionsForSQL, []string{
			"SEARCH r USING INDEX routine_run_session_overlay_idx (platform=? AND session_id=?)",
			"SEARCH w USING INTEGER PRIMARY KEY (rowid=?)",
		}, []any{keys}},
		{"factory-full", factorySessionsSQL, []string{"SCAN factory_attempt USING COVERING INDEX factory_attempt_session_overlay_idx"}, nil},
		{"factory-page", factorySessionsForSQL, []string{
			"SEARCH b USING COVERING INDEX factory_attempt_session_overlay_idx (session_platform=? AND session_id=?)",
			"SEARCH a USING INTEGER PRIMARY KEY (rowid=?)",
		}, []any{keys}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			plan := stateQueryPlan(t, db, tt.query, tt.args...)
			for _, want := range tt.wants {
				if !strings.Contains(plan, want) {
					t.Fatalf("overlay read must use %s, got:\n%s", want, plan)
				}
			}
			if strings.Contains(plan, "TEMP B-TREE") {
				t.Fatalf("overlay read must not sort (the index walk provides the winner order), got:\n%s", plan)
			}
			for _, line := range strings.Split(plan, "\n") {
				if tokens := strings.Split(strings.TrimSpace(line), " "); len(tokens) > 1 && tokens[0] == "SCAN" {
					switch tokens[1] {
					case "r", "b", "w", "a":
						t.Fatalf("overlay read must never scan the history table, got:\n%s", plan)
					}
				}
			}
		})
	}
}

// TestSessionOverlayReadPlans guards the page-bounded reads on a migrated
// database. Observed failing before the covering indexes existed (plain
// table scans): see the profiling note in docs/other/profiling.md.
func TestSessionOverlayReadPlans(t *testing.T) {
	d := openTestStateDB(t)
	assertSessionOverlayPlans(t, d.db)
}

// TestSessionOverlayIndexMigration checks the appended v137 migration on both
// a fresh and an upgraded database, mirroring the running-index migration
// test. Without the appended migration the plan assertions above fail: the
// queries fall back to scanning every retained run and attempt.
func TestSessionOverlayIndexMigration(t *testing.T) {
	const previousVersion = 136
	for _, upgrade := range []bool{false, true} {
		t.Run(fmt.Sprintf("upgrade=%t", upgrade), func(t *testing.T) {
			db := migrateToLatestFrom(t, previousVersion, upgrade)
			version, err := currentSchemaVersion(db)
			if err != nil || version != latestSchemaVersion {
				t.Fatalf("schema version = %d, %v; want %d", version, err, latestSchemaVersion)
			}
			assertSessionOverlayPlans(t, db)
		})
	}
}

// migrateToLatestFrom opens a disposable database at previousVersion (when
// upgrade) or empty, runs the full migration, and returns the raw handle.
func migrateToLatestFrom(t *testing.T, previousVersion int, upgrade bool) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if upgrade {
		if err := ensureSchemaVersionTable(db); err != nil {
			t.Fatal(err)
		}
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		for v := 1; v <= previousVersion; v++ {
			if err := applyMigration(tx, v); err != nil {
				t.Fatalf("apply v%d: %v", v, err)
			}
		}
		if _, err := tx.Exec(`INSERT INTO schema_version VALUES (?, 0)`, previousVersion); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(db); err != nil {
		t.Fatal(err)
	}
	return db
}
