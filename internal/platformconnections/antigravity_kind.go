package platformconnections

import "database/sql"

// migrateAntigravityKind rebuilds the kind-checked tables, which SQLite cannot
// alter in place. Module migrations run before foreign-key enforcement, so the
// dependents' REFERENCES resolve to the rebuilt table after the rename. Rowids
// are copied because inventory order is rowid order.
func migrateAntigravityKind(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE platform_connection_next (
			id TEXT PRIMARY KEY NOT NULL,
			kind TEXT NOT NULL CHECK(kind IN ('opencode','claudecode','codex','antigravity')),
			name TEXT NOT NULL CHECK(length(name)>0),
			configuration TEXT NOT NULL CHECK(configuration IN ('existing','isolated')),
			directory TEXT NOT NULL,
			enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
			removed INTEGER NOT NULL DEFAULT 0 CHECK(removed IN (0,1)),
			legacy_kind TEXT UNIQUE CHECK(legacy_kind IS NULL OR (legacy_kind=kind AND configuration='existing')),
			native_directory TEXT NOT NULL DEFAULT '',
			CHECK(removed=0 OR enabled=0),
			CHECK(kind<>'antigravity' OR configuration='existing')
		);
		INSERT INTO platform_connection_next(rowid,id,kind,name,configuration,directory,enabled,removed,legacy_kind,native_directory)
			SELECT rowid,id,kind,name,configuration,directory,enabled,removed,legacy_kind,native_directory FROM platform_connection;
		DROP TABLE platform_connection;
		ALTER TABLE platform_connection_next RENAME TO platform_connection;
		CREATE UNIQUE INDEX platform_connection_native_directory ON platform_connection(kind,native_directory)
			WHERE kind IN ('claudecode','codex','antigravity') AND native_directory<>'';
		-- agy cannot pin an account and Ocman's private Antigravity runtime is
		-- owner-wide, so even a moved native store is the same identity.
		CREATE UNIQUE INDEX platform_connection_antigravity_owner ON platform_connection(kind) WHERE kind='antigravity';
		CREATE TRIGGER platform_connection_native_identity_required BEFORE INSERT ON platform_connection
		WHEN NEW.kind IN ('claudecode','codex','antigravity') AND NEW.directory<>'' AND NEW.native_directory=''
		BEGIN SELECT RAISE(ABORT,'native configuration physical identity is required'); END;

		CREATE TABLE platform_connection_setup_next (
			id TEXT PRIMARY KEY NOT NULL,
			connection_id TEXT NOT NULL UNIQUE,
			kind TEXT NOT NULL CHECK(kind IN ('opencode','claudecode','codex','antigravity')),
			configuration TEXT NOT NULL CHECK(configuration IN ('existing','isolated')),
			directory TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','saved','canceled')),
			CHECK(kind<>'antigravity' OR configuration='existing')
		);
		INSERT INTO platform_connection_setup_next(rowid,id,connection_id,kind,configuration,directory,status)
			SELECT rowid,id,connection_id,kind,configuration,directory,status FROM platform_connection_setup;
		DROP TABLE platform_connection_setup;
		ALTER TABLE platform_connection_setup_next RENAME TO platform_connection_setup;
		CREATE INDEX platform_connection_setup_pending ON platform_connection_setup(status) WHERE status='pending';`)
	return err
}
