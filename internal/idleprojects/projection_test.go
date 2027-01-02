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

// The sweep must decide on the narrow stored rows as it does on complete ones.
func TestSweepDecidesAlikeOnProjectionAndFullRows(t *testing.T) {
	const parent, child = "ocm_00000001-0000-0000-0000-000000000001", "ocm_00000002-0000-0000-0000-000000000002"
	for _, tc := range []struct {
		name, change string // change applies to the child's sidebar row
		childArchive int64
		want         bool
	}{
		{"archived and quiet", ``, 100, true},
		{"normal session is not archived", ``, 0, false},
		{"native child needs no archive", `parent_id='` + parent + `'`, 0, true},
		{"helper title needs no archive", `title='(naming subagent)'`, 0, true},
		{"activity after archiving", `updated_at=101`, 100, false},
		{"stored turn still waiting", `inferred_status='waiting'`, 100, false},
		{"stored prompt without a reply", `last_role='user',last_finish='',inferred_status=''`, 100, true},
		{"unfinished reply", `inferred_status='busy'`, 100, true},
		{"deleted by its source", `source_deleted=1`, 0, true},
		{"hidden helper", `is_subagent=1`, 0, true},
		{"other project", `directory='/other'`, 0, true},
		{"missing directory of this project", `directory='/gone'`, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			for _, id := range []string{parent, child} {
				_, err = store.SQL().ExecContext(ctx, `INSERT INTO session_catalog
					(id,owner_id,platform,directory,title,origin,creation_state,source_key,native_id,created_at,updated_at)
					VALUES (?,'owner','test','/repo','','external','ready','source',?,1,100)`, id, "native-"+id)
				must(t, err)
				_, err = conn.ExecContext(ctx, `INSERT INTO session_sidebar
					(instance_id,id,title,directory,project_id,parent_id,created_at,updated_at,last_message_at,source_deleted,is_subagent,source_child,project_directory,inferred_status,last_role,last_finish,last_error)
					VALUES ('instance',?,'title','/repo','','',1,100,100,0,0,0,'/repo','done','assistant','stop','')`, id)
				must(t, err)
			}
			if tc.change != "" {
				_, err = conn.ExecContext(ctx, `UPDATE session_sidebar SET `+tc.change+` WHERE id=?`, child)
				must(t, err)
			}
			must(t, store.ArchiveSession(ctx, "test", parent, 100))
			if tc.childArchive != 0 {
				must(t, store.ArchiveSession(ctx, "test", child, tc.childArchive))
			}
			reader, err := sidebar.Open(history.FilePath(), corePath)
			must(t, err)
			t.Cleanup(func() { _ = reader.Close() })
			projected := projectionPlatform{&fakePlatform{}, reader}
			// Ordinary sidebar rows, minus those the cleanup inventory leaves out.
			complete, err := projected.SidebarSessions(ctx, platforms.SidebarQuery{})
			must(t, err)
			runtime := &fakeRuntime{roots: []string{"/repo"}, missing: map[string]bool{"/gone": true}, historical: map[string]string{child: "/repo"}}
			for name, platform := range map[string]platforms.Platform{"projection": projected, "full rows": &fakePlatform{sessions: complete}} {
				m := New(Deps{Store: store})
				_, _, idle, err := m.eligible(ctx, Target{Platform: platform, Runtime: runtime}, "/repo", false)
				if err != nil || idle != tc.want {
					t.Errorf("%s: idle = %v, want %v (%v)", name, idle, tc.want, err)
				}
			}
		})
	}
}
