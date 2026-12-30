package statev2

import (
	"context"
	"fmt"
)

// MaintenanceSummaries is SessionSummaries for a whole instance without message
// counts, tokens, costs or models. Worktree cleanup only needs status and
// activity times, and must read every session within a short deadline. The latest
// message comes from the sidebar row, written in the same transaction as it.
func (d *DB) MaintenanceSummaries(ctx context.Context, instance string) ([]SessionSummary, error) {
	if instance == "" {
		return nil, fmt.Errorf("statev2: session instance is required")
	}
	rows, err := d.reader().QueryContext(ctx, `WITH timings AS (
		SELECT session_id,max(CASE WHEN role='assistant' THEN completed_at ELSE 0 END) AS completed,
		max(CASE WHEN role='user' THEN time_created ELSE 0 END) AS prompted
		FROM analytics_fact WHERE instance_id=? GROUP BY session_id)
		SELECT s.id,s.title,s.directory,s.parent_id,s.project_id,s.created_at,s.updated_at,s.revision,s.extensions,s.read_format,s.is_subagent,
		COALESCE(t.completed,0),COALESCE(t.prompted,0),
		b.id IS NOT NULL,COALESCE(b.last_message_at,0),COALESCE(b.last_role,''),COALESCE(b.last_finish,''),COALESCE(b.last_error,'')
		FROM session s LEFT JOIN session_sidebar b ON b.instance_id=s.instance_id AND b.id=s.id
		LEFT JOIN timings t ON t.session_id=s.id
		WHERE s.instance_id=? AND s.source_deleted=0`, instance, instance)
	if err != nil {
		return nil, err
	}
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
			// Without it an unfinished turn would read as done.
			return nil, fmt.Errorf("statev2: session %s has no sidebar row", s.SessionID)
		}
		s.Extensions = []byte(ext)
		out = append(out, s)
	}
	return out, rows.Err()
}
