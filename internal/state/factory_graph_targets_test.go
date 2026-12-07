package state

import (
	"reflect"
	"testing"

	"github.com/ocman/ocman/internal/factory/model"
)

func TestFactoryGraphTargetsMatchIssueLists(t *testing.T) {
	db := openTestStateDB(t)
	ctx := t.Context()
	if empty, err := db.ListFactoryGraphTargets(ctx); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty catalog = %v, %v", empty, err)
	}
	_, err := db.db.ExecContext(ctx, `
		INSERT INTO factory_project (path, created_at) VALUES ('/other', 1), ('/repo', 2);
		INSERT INTO factory_epic (id, status, goal, brief, project_path, created_at, updated_at) VALUES
			('closed', 'closed', 'Old epic', '', '/other', 1, 1), ('live', 'open', 'Live epic', '', '/repo', 2, 2);
		INSERT INTO factory_issue (id, epic_id, project_path, kind, title, status, created_at) VALUES
			('delivery', 'closed', '/other', 'delivery', 'Delivered', 'closed', 1),
			('task-b', 'live', '/repo', 'task', 'Second ticket', 'open', 4),
			('root', 'live', '/repo', 'mol', 'Root', 'open', 5),
			('task-a', 'live', '/repo', 'task', 'First ticket', 'deferred', 3),
			('deleted', 'live', '/repo', 'task', 'Removed', 'open', 5);
		INSERT INTO factory_removed_issue (issue_id, plan_id, plan_revision, removed_at) VALUES ('deleted', 'live', 1, 6);
	`)
	if err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		var want []model.GraphTarget
		for _, id := range []string{"closed", "live"} {
			for _, issue := range mustListFactoryIssues(t, db, id) {
				want = append(want, model.GraphTarget{ID: issue.ID, EpicID: issue.EpicID, Project: issue.Project, Kind: issue.Kind, Title: issue.Title, Status: issue.Status, CreatedAt: issue.CreatedAt})
			}
		}
		if got, err := db.ListFactoryGraphTargets(ctx); err != nil || !reflect.DeepEqual(got, want) || len(got) != 4 {
			t.Fatalf("catalog = %#v, %v; want %#v", got, err, want)
		}
	}
	check()
	if _, err := db.db.ExecContext(ctx, `UPDATE factory_issue SET title = 'Updated', status = 'closed' WHERE id = 'task-b'`); err != nil {
		t.Fatal(err)
	}
	check()
}
