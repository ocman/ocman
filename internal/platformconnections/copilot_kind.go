package platformconnections

import "database/sql"

// migrateCopilotKind rebuilds the kind-checked tables to accept GitHub Copilot,
// the same way migrateGrokKind did.
func migrateCopilotKind(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE platform_connection_next (
			id TEXT PRIMARY KEY NOT NULL,
			kind TEXT NOT NULL CHECK(kind IN ('opencode','claudecode','codex','antigravity','grok','junie','kiro','copilot')),
			name TEXT NOT NULL CHECK(length(name)>0),
			configuration TEXT NOT NULL CHECK(configuration IN ('existing','isolated')),
			directory TEXT NOT NULL,
			enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
			removed INTEGER NOT NULL DEFAULT 0 CHECK(removed IN (0,1)),
			legacy_kind TEXT UNIQUE CHECK(legacy_kind IS NULL OR (legacy_kind=kind AND configuration='existing')),
			native_directory TEXT NOT NULL DEFAULT '',
			default_login INTEGER NOT NULL DEFAULT 0,
			CHECK(removed=0 OR enabled=0),
			CHECK(kind NOT IN ('antigravity','grok','junie','kiro','copilot') OR configuration='existing')
		);
		INSERT INTO platform_connection_next(rowid,id,kind,name,configuration,directory,enabled,removed,legacy_kind,native_directory,default_login)
			SELECT rowid,id,kind,name,configuration,directory,enabled,removed,legacy_kind,native_directory,default_login FROM platform_connection;
		DROP TABLE platform_connection;
		ALTER TABLE platform_connection_next RENAME TO platform_connection;
		CREATE UNIQUE INDEX platform_connection_native_directory ON platform_connection(kind,native_directory)
			WHERE kind IN ('claudecode','codex','antigravity','grok','junie','kiro','copilot') AND native_directory<>'';
		CREATE UNIQUE INDEX platform_connection_antigravity_owner ON platform_connection(kind) WHERE kind='antigravity';
		-- These use the machine's own configuration, so there is one per owner.
		CREATE UNIQUE INDEX platform_connection_grok_owner ON platform_connection(kind) WHERE kind='grok';
		CREATE UNIQUE INDEX platform_connection_junie_owner ON platform_connection(kind) WHERE kind='junie';
		CREATE UNIQUE INDEX platform_connection_kiro_owner ON platform_connection(kind) WHERE kind='kiro';
		CREATE UNIQUE INDEX platform_connection_copilot_owner ON platform_connection(kind) WHERE kind='copilot';
		CREATE TRIGGER platform_connection_native_identity_required BEFORE INSERT ON platform_connection
		WHEN NEW.kind IN ('claudecode','codex','antigravity','grok','junie','kiro','copilot') AND NEW.directory<>'' AND NEW.native_directory=''
		BEGIN SELECT RAISE(ABORT,'native configuration physical identity is required'); END;

		CREATE TABLE platform_connection_setup_next (
			id TEXT PRIMARY KEY NOT NULL,
			connection_id TEXT NOT NULL UNIQUE,
			kind TEXT NOT NULL CHECK(kind IN ('opencode','claudecode','codex','antigravity','grok','junie','kiro','copilot')),
			configuration TEXT NOT NULL CHECK(configuration IN ('existing','isolated')),
			directory TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','saved','canceled')),
			specific INTEGER NOT NULL DEFAULT 0,
			default_login INTEGER NOT NULL DEFAULT 0,
			CHECK(kind NOT IN ('antigravity','grok','junie','kiro','copilot') OR configuration='existing')
		);
		INSERT INTO platform_connection_setup_next(rowid,id,connection_id,kind,configuration,directory,status,specific,default_login)
			SELECT rowid,id,connection_id,kind,configuration,directory,status,specific,default_login FROM platform_connection_setup;
		DROP TABLE platform_connection_setup;
		ALTER TABLE platform_connection_setup_next RENAME TO platform_connection_setup;
		CREATE INDEX platform_connection_setup_pending ON platform_connection_setup(status) WHERE status='pending';`)
	return err
}
