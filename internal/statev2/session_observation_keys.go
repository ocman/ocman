package statev2

import (
	"context"
	"fmt"
	"strings"
)

// Session observations are addressed by Ocman session ID. Rows copied from the
// pre-v35 tables keep their native IDs until RekeySessionObservations maps
// them. Live sidebar observations are rewritten on every snapshot, so the
// legacy lease table is emptied and left unused (older migrations still alter
// it); background completion times are kept. Stores from
// early v32 builds may lack the legacy tables, so they are
// created first. Every step is repeatable: re-running the shipped CREATE statements
// only recreates empty legacy tables, which this migration drops again.
const sessionObservationKeySchema = reportedUsageSchema + sessionPlanSchema + sessionCompactionSchema + `
CREATE TABLE IF NOT EXISTS session_usage_report (
 instance_id TEXT NOT NULL REFERENCES instance(id),
 session_id TEXT NOT NULL CHECK(session_id <> ''),
 used INTEGER NOT NULL CHECK(used >= 0), size INTEGER NOT NULL CHECK(size > 0),
 amount REAL, currency TEXT, observed_at INTEGER NOT NULL,
 PRIMARY KEY(instance_id, session_id)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS session_plan_entry (
 instance_id TEXT NOT NULL REFERENCES instance(id),
 session_id TEXT NOT NULL, plan_id TEXT NOT NULL,
 body TEXT, inserted_at INTEGER NOT NULL, observed_at INTEGER NOT NULL,
 PRIMARY KEY(instance_id, session_id, plan_id)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS session_compaction_entry (
 instance_id TEXT NOT NULL REFERENCES instance(id),
 session_id TEXT NOT NULL, compaction_id TEXT NOT NULL,
 inserted_at INTEGER NOT NULL, observed_at INTEGER NOT NULL, body TEXT NOT NULL,
 PRIMARY KEY(instance_id, session_id, compaction_id)
) WITHOUT ROWID;
INSERT OR IGNORE INTO session_usage_report SELECT * FROM reported_usage;
INSERT OR IGNORE INTO session_plan_entry SELECT * FROM session_plan;
INSERT OR IGNORE INTO session_compaction_entry SELECT * FROM session_compaction;
DROP TABLE reported_usage;
DROP TABLE session_plan;
DROP TABLE session_compaction;
CREATE TABLE IF NOT EXISTS sidebar_session_observation (
 owner_id TEXT NOT NULL,platform TEXT NOT NULL,source_key TEXT NOT NULL,session_id TEXT NOT NULL,
 generation TEXT NOT NULL,status TEXT NOT NULL,resets_at INTEGER NOT NULL,pending_permission INTEGER NOT NULL,pending_question INTEGER NOT NULL,
 background_tasks INTEGER NOT NULL DEFAULT 0,background_services INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(owner_id,platform,source_key,session_id)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS sidebar_session_completion (
 owner_id TEXT NOT NULL,platform TEXT NOT NULL,source_key TEXT NOT NULL,session_id TEXT NOT NULL,
 completed_at INTEGER NOT NULL,
 PRIMARY KEY(owner_id,platform,source_key,session_id)
) WITHOUT ROWID;
` + sidebarBackgroundCompletionSchema + `
INSERT OR IGNORE INTO sidebar_session_completion SELECT * FROM sidebar_background_completion;
DROP TABLE sidebar_background_completion;
DELETE FROM sidebar_observation;`

var sessionObservationTables = []string{"session_usage_report", "session_plan_entry", "session_compaction_entry"}

// UnkeyedSessionObservations lists the pre-v35 native IDs one instance still
// stores session observations under.
func (d *DB) UnkeyedSessionObservations(ctx context.Context, instanceID string) ([]string, error) {
	parts := make([]string, len(sessionObservationTables))
	args := make([]any, len(sessionObservationTables))
	for i, table := range sessionObservationTables {
		parts[i] = `SELECT session_id FROM ` + table + ` WHERE instance_id=? AND session_id NOT GLOB 'ocm_*'`
		args[i] = instanceID
	}
	instance, err := d.Instance(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	parts = append(parts, `SELECT session_id FROM sidebar_session_completion WHERE owner_id=? AND platform=? AND source_key=? AND session_id NOT GLOB 'ocm_*'`)
	args = append(args, instance.OwnerID, instance.Platform, instance.SourceKey)
	rows, err := d.reader().QueryContext(ctx, strings.Join(parts, " UNION ")+" ORDER BY 1", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// RekeySessionObservations moves one instance's pre-v35 rows to their Ocman
// session IDs. Rows already written under an Ocman ID win, and the superseded
// native duplicates are removed. Native rows with no mapping are history and
// stay under their native key until a later startup can map them.
func (d *DB) RekeySessionObservations(ctx context.Context, instanceID string, identities map[string]string) error {
	instance, err := d.Instance(ctx, instanceID)
	if err != nil {
		return err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for native, id := range identities {
		if native == "" || strings.HasPrefix(native, "ocm_") || !strings.HasPrefix(id, "ocm_") {
			return fmt.Errorf("statev2: invalid session observation rekey %q -> %q: %w", native, id, ErrIdentityConflict)
		}
		for _, table := range sessionObservationTables {
			if _, err := tx.ExecContext(ctx, `UPDATE OR IGNORE `+table+` SET session_id=? WHERE instance_id=? AND session_id=?`, id, instanceID, native); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE OR IGNORE sidebar_session_completion SET session_id=? WHERE owner_id=? AND platform=? AND source_key=? AND session_id=?`,
			id, instance.OwnerID, instance.Platform, instance.SourceKey, native); err != nil {
			return err
		}
		// Whatever is left under this native key lost a conflict to a row
		// already stored under the Ocman ID.
		for _, table := range sessionObservationTables {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE instance_id=? AND session_id=?`, instanceID, native); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sidebar_session_completion WHERE owner_id=? AND platform=? AND source_key=? AND session_id=?`,
			instance.OwnerID, instance.Platform, instance.SourceKey, native); err != nil {
			return err
		}
	}
	return tx.Commit()
}
