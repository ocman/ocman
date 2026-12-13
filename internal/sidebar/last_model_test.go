package sidebar

import (
	"database/sql"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

func TestSidebarRowsCarryLastModel(t *testing.T) {
	r, _, history := sidebarInventory(t, 2)
	conn, err := sql.Open("sqlite", history.FilePath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`INSERT INTO session_sidebar_model VALUES('instance','ocm_00000001-0000-0000-0000-000000000001','anthropic/claude-sonnet-4-5')`); err != nil {
		t.Fatal(err)
	}
	rows, err := r.Sessions(t.Context(), Scope{Owner: "owner", Platform: "test", Source: "source", Generation: "g"}, platforms.SidebarQuery{})
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	got := map[string]string{}
	for _, row := range rows {
		got[row.ID] = row.LastModel
	}
	if got["ocm_00000001-0000-0000-0000-000000000001"] != "anthropic/claude-sonnet-4-5" || got["ocm_00000002-0000-0000-0000-000000000002"] != "" {
		t.Fatalf("last models=%v", got)
	}
}
