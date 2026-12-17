package statev2

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ocman/ocman/internal/sessionplan"
)

const sessionPlanSchema = `
CREATE TABLE IF NOT EXISTS session_plan (
 instance_id TEXT NOT NULL REFERENCES instance(id),
 native_id TEXT NOT NULL, plan_id TEXT NOT NULL,
 body TEXT, inserted_at INTEGER NOT NULL, observed_at INTEGER NOT NULL,
 PRIMARY KEY(instance_id, native_id, plan_id)
) WITHOUT ROWID;`

// Replacements preserve presentation order. Tombstones prevent an older
// update from resurrecting an already removed plan after reconnect.
func (d *DB) RecordSessionPlan(ctx context.Context, instanceID, sessionID string, c sessionplan.Change) (bool, error) {
	if sessionID == "" || c.Plan.ID == "" || c.ObservedAt <= 0 {
		return false, fmt.Errorf("invalid session plan change")
	}
	var body any
	if !c.Removed {
		data, err := json.Marshal(c.Plan)
		if err != nil {
			return false, err
		}
		body = string(data)
	}
	result, err := d.db.ExecContext(ctx, `INSERT INTO session_plan_entry
 SELECT ?,?,?,?,?,? WHERE ? IS NOT NULL OR EXISTS (SELECT 1 FROM session_plan_entry WHERE instance_id=? AND session_id=? AND plan_id=?)
 ON CONFLICT(instance_id,session_id,plan_id) DO UPDATE SET body=excluded.body, observed_at=excluded.observed_at
 WHERE excluded.observed_at>session_plan_entry.observed_at`, instanceID, sessionID, c.Plan.ID, body, c.ObservedAt, c.ObservedAt,
		body, instanceID, sessionID, c.Plan.ID)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n != 0, err
}

func (d *DB) SessionPlans(ctx context.Context, instanceID, sessionID string) ([]sessionplan.Plan, error) {
	rows, err := d.reader().QueryContext(ctx, `SELECT body FROM session_plan_entry WHERE instance_id=? AND session_id=? AND body IS NOT NULL ORDER BY inserted_at,plan_id`, instanceID, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var plans []sessionplan.Plan
	for rows.Next() {
		var data []byte
		var p sessionplan.Plan
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &p); err != nil {
			return nil, err
		}
		plans = append(plans, p)
	}
	return plans, rows.Err()
}
