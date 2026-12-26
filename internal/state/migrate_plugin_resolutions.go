package state

import "database/sql"

// v144 rebuilds permission_lifecycle, because SQLite cannot widen a CHECK in
// place: resolution also records a plugin answering its own run's prompt.
func migratePluginPermissionResolutions(tx *sql.Tx) error {
	// Repaired/stamped databases may not contain the feature table.
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='permission_lifecycle')`).Scan(&exists); err != nil || !exists {
		return err
	}
	const columns = `platform, session_id, permission_id, directory, project_root, requested_at,
		judge_started_at, judge_completed_at, resolved_at, evaluation_method, evaluation_result,
		resolution, manually_preempted`
	_, err := tx.Exec(`
		CREATE TABLE permission_lifecycle_v144 (
			platform            TEXT    NOT NULL,
			session_id          TEXT    NOT NULL,
			permission_id       TEXT    NOT NULL,
			directory           TEXT    NOT NULL,
			project_root        TEXT    NOT NULL DEFAULT '',
			requested_at        INTEGER NOT NULL,
			judge_started_at    INTEGER NOT NULL DEFAULT 0,
			judge_completed_at  INTEGER NOT NULL DEFAULT 0,
			resolved_at         INTEGER NOT NULL DEFAULT 0,
			evaluation_method   TEXT    NOT NULL DEFAULT '' CHECK (evaluation_method IN ('', 'judge', 'cache', 'denylist')),
			evaluation_result   TEXT    NOT NULL DEFAULT '' CHECK (evaluation_result IN ('', 'safe', 'unsafe', 'cache-safe', 'denylisted', 'error')),
			resolution          TEXT    NOT NULL DEFAULT '' CHECK (resolution IN ('', 'auto-approved', 'user-once', 'user-always', 'user-rejected', 'cancelled', 'plugin-once', 'plugin-rejected')),
			manually_preempted  INTEGER NOT NULL DEFAULT 0 CHECK (manually_preempted IN (0, 1)),
			PRIMARY KEY (platform, session_id, permission_id)
		);
		INSERT INTO permission_lifecycle_v144 (` + columns + `) SELECT ` + columns + ` FROM permission_lifecycle;
		DROP TABLE permission_lifecycle;
		ALTER TABLE permission_lifecycle_v144 RENAME TO permission_lifecycle;
		CREATE INDEX permission_lifecycle_dashboard_idx ON permission_lifecycle (project_root, requested_at);
		CREATE INDEX permission_lifecycle_platform_idx ON permission_lifecycle (platform, requested_at);
		CREATE INDEX permission_lifecycle_requested ON permission_lifecycle (requested_at);
	`)
	return err
}
