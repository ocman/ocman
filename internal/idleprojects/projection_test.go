package idleprojects

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/sidebar"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2"
	"github.com/ocman/ocman/internal/statev2/statev2test"
)

type projectionPlatform struct {
	*fakePlatform
	reader *sidebar.Reader
}

func (p projectionPlatform) SidebarSessions(ctx context.Context, q platforms.SidebarQuery) ([]db.Session, error) {
	return p.reader.Sessions(ctx, sidebar.Scope{Owner: "owner", Platform: "test", Source: "source"}, q)
}

func TestSweepIgnoresPinnedDeletedProjectionRow(t *testing.T) {
	const kept = "ocm_00000001-0000-0000-0000-000000000001"
	const gone = "ocm_00000002-0000-0000-0000-000000000002"
	ctx := t.Context()
	corePath := statetest.Path(t, sessioncatalog.Schema)
	store, err := state.Open(corePath, sessioncatalog.Schema)
	must(t, err)
	t.Cleanup(func() { _ = store.Close() })
	history := statev2test.Open(t)
	must(t, history.RegisterInstance(ctx, statev2.Instance{ID: "instance", OwnerID: "owner", Platform: "test", SourceKey: "source"}))
	conn, err := sql.Open("sqlite", history.FilePath())
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = store.SQL().ExecContext(ctx, `INSERT INTO session_catalog
        (id,owner_id,platform,directory,title,origin,creation_state,source_key,native_id,created_at,updated_at) VALUES
        (?,'owner','test','/repo','kept','external','ready','source','native-kept',1,100),
        (?,'owner','test','/repo','gone','external','ready','source','native-gone',1,100)`, kept, gone)
	must(t, err)
	_, err = conn.ExecContext(ctx, `INSERT INTO session_sidebar
        (instance_id,id,title,directory,project_id,parent_id,created_at,updated_at,last_message_at,source_deleted,is_subagent,source_child,project_directory,inferred_status,last_role,last_finish,last_error) VALUES
        ('instance',?,'kept','/repo','','',1,100,100,0,0,0,'/repo','done','assistant','stop',''),
        ('instance',?,'gone','/repo','','',1,100,100,1,0,0,'/repo','done','assistant','stop','')`, kept, gone)
	must(t, err)
	must(t, store.PinSession(ctx, "test", gone))
	must(t, store.ArchiveSession(ctx, "test", kept, 100))
	must(t, store.SetSetting(ctx, setting, "1"))
	reader, err := sidebar.Open(history.FilePath(), corePath)
	must(t, err)
	t.Cleanup(func() { _ = reader.Close() })
	p := projectionPlatform{&fakePlatform{sessions: []db.Session{{ID: kept, Directory: "/repo", TimeUpdated: 100, Status: db.StatusDone}}}, reader}
	rows, err := p.SidebarSessions(ctx, platforms.SidebarQuery{})
	must(t, err)
	if len(rows) != 2 {
		t.Fatalf("sidebar returned %d rows; pinned deleted session must stay visible", len(rows))
	}
	runtime := &fakeRuntime{roots: []string{"/repo"}}
	m := New(Deps{Store: store, Targets: func() []Target { return []Target{{Platform: p, Runtime: runtime}} }})
	now := time.Now()
	sweep(t, m, now)
	sweep(t, m, now.Add(time.Minute))
	if runtime.stops != 1 {
		t.Fatalf("stops = %d, want 1; pinned deleted row must not block cleanup", runtime.stops)
	}
}
