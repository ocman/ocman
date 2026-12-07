package state

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

func TestPermissionWaitIndexesMigration(t *testing.T) {
	const previousVersion = 136
	for _, upgrade := range []bool{false, true} {
		t.Run(fmt.Sprintf("upgrade=%t", upgrade), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.db")
			raw, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = raw.Close() })
			raw.SetMaxOpenConns(1)
			if upgrade {
				if err := ensureSchemaVersionTable(raw); err != nil {
					t.Fatal(err)
				}
				tx, err := raw.Begin()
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
			if err := migrate(raw); err != nil {
				t.Fatal(err)
			}
			if version, err := currentSchemaVersion(raw); err != nil || version != latestSchemaVersion {
				t.Fatalf("schema version = %d, %v; want %d", version, err, latestSchemaVersion)
			}
			for _, name := range []string{"permission_lifecycle_platform_idx", "agent_user_wait_platform_idx"} {
				var exists bool
				if err := raw.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='index' AND name=?)`, name).Scan(&exists); err != nil || !exists {
					t.Errorf("index %s missing after migration: %v", name, err)
				}
			}
			if err := migrate(raw); err != nil {
				t.Fatalf("repeat migration: %v", err)
			}
		})
	}
}
