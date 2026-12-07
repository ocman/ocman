package state

import (
	"context"
	"fmt"

	"github.com/ocman/ocman/internal/factory/model"
)

// ListFactoryGraphTargets keeps closed issues (existing links can be removed
// and closed deliveries can be merge-gated), but excludes soft-deleted work.
// The picker uses raw status, not derived dispatch state.
func (d *DB) ListFactoryGraphTargets(ctx context.Context) ([]model.GraphTarget, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT i.id, i.epic_id, i.project_path, i.kind, i.title, i.status, i.created_at
		FROM factory_epic e JOIN factory_issue i ON i.epic_id = e.id
		LEFT JOIN factory_removed_issue r ON r.issue_id = i.id WHERE r.issue_id IS NULL
		ORDER BY e.created_at, e.id, CASE i.kind WHEN 'mol' THEN 0 WHEN 'plan' THEN 1 WHEN 'gate' THEN 2 ELSE 3 END, i.created_at, i.rowid`)
	if err != nil {
		return nil, fmt.Errorf("listing Factory graph targets: %w", err)
	}
	defer rows.Close()
	targets := []model.GraphTarget{}
	for rows.Next() {
		var target model.GraphTarget
		if err := rows.Scan(&target.ID, &target.EpicID, &target.Project, &target.Kind, &target.Title, &target.Status, &target.CreatedAt); err != nil {
			return nil, fmt.Errorf("scanning Factory graph target: %w", err)
		}
		targets = append(targets, target)
	}
	return targets, rows.Err()
}
