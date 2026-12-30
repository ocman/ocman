package statev2

import (
	"context"
	"fmt"
)

// SessionInstances lists every session source an owner ever had, whichever
// platform it came from and whether or not that platform is still installed.
func (d *DB) SessionInstances(ctx context.Context, owner string) ([]Instance, error) {
	if owner == "" {
		return nil, fmt.Errorf("statev2: owner is required")
	}
	rows, err := d.reader().QueryContext(ctx, `SELECT id,owner_id,platform,source_key,name FROM instance WHERE owner_id=? AND id<>? ORDER BY id`, owner, HelperInstanceID(owner))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Instance{}
	for rows.Next() {
		var row Instance
		if err := rows.Scan(&row.ID, &row.OwnerID, &row.Platform, &row.SourceKey, &row.Name); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// LastSidebarObservations returns the last recorded live state of one source by
// session ID. It ignores the lease: right after a restart, the previous run's
// observations are the best evidence of prompts and services that are still open.
func (d *DB) LastSidebarObservations(ctx context.Context, scope Instance) (map[string]SidebarObservation, error) {
	rows, err := d.reader().QueryContext(ctx, `SELECT session_id,status,resets_at,pending_permission,pending_question,background_tasks,background_services
		FROM sidebar_session_observation WHERE owner_id=? AND platform=? AND source_key=?`, scope.OwnerID, scope.Platform, scope.SourceKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]SidebarObservation{}
	for rows.Next() {
		var id string
		var o SidebarObservation
		if err := rows.Scan(&id, &o.Status, &o.ResetsAt, &o.PendingPermission, &o.PendingQuestion, &o.BackgroundTasks, &o.BackgroundServices); err != nil {
			return nil, err
		}
		out[id] = o
	}
	return out, rows.Err()
}
