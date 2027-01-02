package server

import (
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/pluginsmod"
	"github.com/ocman/ocman/internal/sessionfailure"
	"github.com/ocman/ocman/internal/statev2"
)

// A turn ends while ocman is down, in an old session that earlier sweeps proved
// settled, and its history is imported only after the restart's full sweep. The
// next sweep delivers it, and a further restart does not repeat it.
func TestPluginSessionSweepFindsTurnImportedLater(t *testing.T) {
	srv, raw := testServerWithRawDB(t)
	defer raw.Close()
	execAll(t, raw, []string{
		`INSERT INTO session (id,title,directory,time_created,time_updated) VALUES ('ses-plug','t','/tmp',100,200)`,
		`INSERT INTO message (id,session_id,time_created,data) VALUES ('m1','ses-plug',100,'{"role":"user","time":{"created":100}}'),
			('m2','ses-plug',200,'{"role":"assistant","finish":"stop","time":{"created":200,"completed":200}}')`,
		`INSERT INTO part (id,message_id,session_id,time_created,data) VALUES ('p1','m1','ses-plug',100,'{"type":"text","text":"prompt"}'),
			('p2','m2','ses-plug',200,'{"type":"text","text":"first"}')`,
	})
	ingestRaw(t, srv, 1)
	id := canonicalID(t, srv, "ses-plug")
	ctx := t.Context()
	if err := pluginsmod.NewStore(srv.stateDB).LinkPluginSession(ctx, "opencode", id, "org.example.late"); err != nil {
		t.Fatal(err)
	}
	restart := func() *pluginsmod.Module {
		// Old links and receipts are outside the window every sweep checks.
		if _, err := srv.stateDB.SQL().Exec(`UPDATE plugin_session SET created_at=1; UPDATE plugin_session_outbox SET status='done',updated_at=1`); err != nil {
			t.Fatal(err)
		}
		return pluginsmod.NewModule(pluginsmod.Deps{Store: srv.stateDB, Binding: srv.pluginSessionBinding, Adapter: srv.adapterForSession,
			StoredSessions: srv.storedPluginSessions, TurnFailures: srv.sessionTurnFailures})
	}
	texts := func() (got []string) {
		rows, err := srv.stateDB.SQL().Query(`SELECT text FROM plugin_session_outbox ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var text string
			if err := rows.Scan(&text); err != nil {
				t.Fatal(err)
			}
			got = append(got, text)
		}
		return got
	}
	settled := func() (proven bool) {
		if err := srv.stateDB.SQL().QueryRow(`SELECT settled FROM plugin_session`).Scan(&proven); err != nil {
			t.Fatal(err)
		}
		return proven
	}
	restart().ReconcileSessionCompletions(ctx)
	if got := texts(); len(got) != 1 || got[0] != "first" || !settled() {
		t.Fatalf("first sweep recorded %q, settled %v", got, settled())
	}

	m := restart()
	m.ReconcileSessionCompletions(ctx)
	execAll(t, raw, []string{
		`INSERT INTO message (id,session_id,time_created,data) VALUES ('m3','ses-plug',300,'{"role":"user","time":{"created":300}}'),
			('m4','ses-plug',400,'{"role":"assistant","finish":"stop","time":{"created":400,"completed":400}}')`,
		`INSERT INTO part (id,message_id,session_id,time_created,data) VALUES ('p3','m3','ses-plug',300,'{"type":"text","text":"more"}'),
			('p4','m4','ses-plug',400,'{"type":"text","text":"second"}')`,
		`UPDATE session SET time_updated=400 WHERE id='ses-plug'`,
	})
	adapter, _ := srv.adapterForSession(ctx, "opencode", id)
	if err := adapter.(platforms.SessionCacheMaintainer).RefreshSession(ctx, id); err != nil {
		t.Fatal(err)
	}
	m.ReconcileSessionCompletions(ctx)
	if got := texts(); len(got) != 2 || got[1] != "second" {
		t.Fatalf("sweep after the import recorded %q", got)
	}
	restart().ReconcileSessionCompletions(ctx)
	if got := texts(); len(got) != 2 || !settled() {
		t.Fatalf("restart recorded %q, settled %v", got, settled())
	}
}

func TestStoredPluginSessionVersions(t *testing.T) {
	srv, raw := testServerWithRawDB(t)
	defer raw.Close()
	ctx := t.Context()
	const root, binding, plain = "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002", "ocm_00000000-0000-4000-8000-000000000003"
	const gone, twice = "ocm_00000000-0000-4000-8000-000000000004", "ocm_00000000-0000-4000-8000-000000000005"
	history := srv.historyAnalytics.Store
	for _, id := range []string{"one", "two"} {
		if err := history.RegisterInstance(ctx, statev2.Instance{ID: id, OwnerID: "owner", Platform: "test", SourceKey: id}); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(instance, id string, revision int64, deleted bool) {
		t.Helper()
		if _, err := history.Commit(ctx, statev2.Batch{ExpectedRevision: revision, Session: statev2.Session{Key: statev2.Key{InstanceID: instance, SessionID: id}, Directory: "/repo", UpdatedAt: 10, SourceDeleted: deleted}}); err != nil {
			t.Fatal(err)
		}
	}
	commit("one", root, 0, false)
	commit("one", binding, 0, false)
	commit("one", plain, 0, false)
	commit("one", gone, 0, true)
	commit("one", twice, 0, false)
	commit("two", twice, 0, false)
	key := func(platform, id string) pluginsmod.SessionKey {
		return pluginsmod.SessionKey{Platform: platform, Session: id}
	}
	read := func() map[pluginsmod.SessionKey]pluginsmod.StoredSession {
		t.Helper()
		got, err := srv.storedPluginSessions(ctx, []pluginsmod.SessionKey{key("test", root), key("test", plain), key("r-machine:test", plain), key("test", gone), key("test", twice), key("test", "missing")})
		if err != nil {
			t.Fatal(err)
		}
		// Only sessions whose own machine is this one, with one live source.
		if len(got) != 2 {
			t.Fatalf("stored sessions = %+v", got)
		}
		return got
	}
	before := read()
	if s := before[key("test", plain)]; s.Session != plain || s.At != 10 {
		t.Fatalf("stored session = %+v", s)
	}
	changed := func(step, id string, old map[pluginsmod.SessionKey]pluginsmod.StoredSession) map[pluginsmod.SessionKey]pluginsmod.StoredSession {
		t.Helper()
		now := read()
		for k := range now {
			if moved := now[k].Version != old[k].Version; moved != (k.Session == id) {
				t.Fatalf("%s: version of %s changed = %v", step, k.Session, moved)
			}
		}
		return now
	}
	// Content can change without moving the session's own timestamp.
	commit("one", plain, 1, false)
	before = changed("import", plain, before)
	if _, err := srv.stateDB.RecordTurnFailure(ctx, "test", sessionfailure.Failure{SessionID: plain, EventID: "e", OccurredAt: 50, Message: "failed"}); err != nil {
		t.Fatal(err)
	}
	before = changed("failure", plain, before)
	if s := before[key("test", plain)]; s.At != 50 {
		t.Fatalf("activity after a failure = %+v", s)
	}
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'test',0,1),(?,1,?,'test',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	before = changed("switch", root, before)
	if s := before[key("test", root)]; s.Session != binding {
		t.Fatalf("switched session = %+v", s)
	}
	if err := history.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.storedPluginSessions(ctx, []pluginsmod.SessionKey{key("test", plain)}); err == nil {
		t.Fatal("unreadable history reported versions")
	}
	srv.historyAnalytics = nil
	if got, err := srv.storedPluginSessions(ctx, nil); err != nil || got != nil {
		t.Fatalf("without history = %+v %v", got, err)
	}
}
