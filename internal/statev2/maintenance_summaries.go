package statev2

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

const maintenanceColumns = `s.id,s.title,s.directory,s.parent_id,s.project_id,s.created_at,s.updated_at,s.revision,s.extensions,s.read_format,s.is_subagent,
		COALESCE(t.completed,0),COALESCE(t.prompted,0),
		b.id IS NOT NULL,COALESCE(b.last_message_at,0),COALESCE(b.last_role,''),COALESCE(b.last_finish,''),COALESCE(b.last_error,'')`

const maintenanceTimings = `max(CASE WHEN f.role='assistant' THEN f.completed_at ELSE 0 END) AS completed,
		max(CASE WHEN f.role='user' THEN f.time_created ELSE 0 END) AS prompted`

const maintenanceSummaries = `WITH timings AS (
		SELECT f.session_id,` + maintenanceTimings + `
		FROM analytics_fact f WHERE f.instance_id=?1 GROUP BY f.session_id)
		SELECT ` + maintenanceColumns + `
		FROM session s LEFT JOIN session_sidebar b ON b.instance_id=s.instance_id AND b.id=s.id
		LEFT JOIN timings t ON t.session_id=s.id
		WHERE s.instance_id=?1 AND s.source_deleted=0`

// The CROSS JOINs start at the picked sessions. A filter on role instead makes
// SQLite walk every fact of the instance through its role-first indexes.
const maintenanceSummariesIn = `WITH picked AS MATERIALIZED (
		SELECT b.id FROM json_each(?2) d CROSS JOIN session_sidebar b ON b.instance_id=?1 AND b.directory=d.value),
		timings AS (
		SELECT f.session_id,` + maintenanceTimings + `
		FROM picked p CROSS JOIN analytics_fact f ON f.instance_id=?1 AND f.session_id=p.id GROUP BY f.session_id)
		SELECT ` + maintenanceColumns + `
		FROM picked p CROSS JOIN session s ON s.instance_id=?1 AND s.id=p.id
		CROSS JOIN session_sidebar b ON b.instance_id=?1 AND b.id=p.id
		LEFT JOIN timings t ON t.session_id=p.id
		WHERE s.source_deleted=0`

// EXCEPT compares two primary keys, so no session row is read unless one is missing.
const maintenanceUnprojected = `SELECT s.id FROM (SELECT id FROM session WHERE instance_id=?1
		EXCEPT SELECT id FROM session_sidebar WHERE instance_id=?1) m
		CROSS JOIN session s ON s.instance_id=?1 AND s.id=m.id WHERE s.source_deleted=0 LIMIT 1`

const maintenanceDirectories = `SELECT DISTINCT directory FROM session_sidebar INDEXED BY sidebar_directory WHERE instance_id=?`

func noSidebarRow(id string) error {
	// Without it an unfinished turn would read as done.
	return fmt.Errorf("statev2: session %s has no sidebar row", id)
}

// MaintenanceSummaries is SessionSummaries for a whole instance without message
// counts, tokens, costs or models. Worktree cleanup only needs status and
// activity times, and must read every session within a short deadline. The latest
// message comes from the sidebar row, written in the same transaction as it.
func (d *DB) MaintenanceSummaries(ctx context.Context, instance string) ([]SessionSummary, error) {
	if instance == "" {
		return nil, fmt.Errorf("statev2: session instance is required")
	}
	rows, err := d.reader().QueryContext(ctx, maintenanceSummaries, instance)
	if err != nil {
		return nil, err
	}
	return scanMaintenance(rows, instance)
}

// MaintenanceSummariesIn is MaintenanceSummaries for the sessions whose directory
// uses accepts. It asks once per distinct stored directory, exactly as stored.
// Like the full read it fails when any session of the instance has no sidebar
// row, because the directories come from those rows.
func (d *DB) MaintenanceSummariesIn(ctx context.Context, instance string, uses func(directory string) bool) ([]SessionSummary, error) {
	if instance == "" {
		return nil, fmt.Errorf("statev2: session instance is required")
	}
	// One snapshot, so a session that moves between directories is not missed.
	tx, err := d.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	missing, err := queryStrings(ctx, tx, maintenanceUnprojected, instance)
	if err != nil {
		return nil, err
	}
	if len(missing) != 0 {
		return nil, noSidebarRow(missing[0])
	}
	directories, err := queryStrings(ctx, tx, maintenanceDirectories, instance)
	if err != nil {
		return nil, err
	}
	used := []string{}
	for _, directory := range directories {
		// uses may read the filesystem, which ignores the deadline.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if uses(directory) {
			used = append(used, directory)
		}
	}
	// Also without a match, so unreadable facts fail this read like the full one.
	raw, err := json.Marshal(used)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, maintenanceSummariesIn, instance, string(raw))
	if err != nil {
		return nil, err
	}
	return scanMaintenance(rows, instance)
}

func scanMaintenance(rows *sql.Rows, instance string) ([]SessionSummary, error) {
	defer rows.Close()
	out := []SessionSummary{}
	for rows.Next() {
		var s SessionSummary
		var ext string
		var projected bool
		s.InstanceID = instance
		if err := rows.Scan(&s.SessionID, &s.Title, &s.Directory, &s.ParentID, &s.ProjectID, &s.CreatedAt, &s.UpdatedAt, &s.Revision, &ext, &s.ReadFormat, &s.Subagent,
			&s.Totals.CompletedAt, &s.Totals.PromptAt,
			&projected, &s.LatestMessageCreated, &s.Totals.Role, &s.Totals.Finish, &s.Totals.Error); err != nil {
			return nil, err
		}
		if !projected {
			return nil, noSidebarRow(s.SessionID)
		}
		s.Extensions = []byte(ext)
		out = append(out, s)
	}
	return out, rows.Err()
}

// SessionIDs lists every session of an instance, source-deleted ones included.
func (d *DB) SessionIDs(ctx context.Context, instance string) ([]string, error) {
	if instance == "" {
		return nil, fmt.Errorf("statev2: session instance is required")
	}
	return queryStrings(ctx, d.reader(), `SELECT id FROM session WHERE instance_id=?`, instance)
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func queryStrings(ctx context.Context, q queryer, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
}
