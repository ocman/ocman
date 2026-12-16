package server

import (
	"testing"

	"github.com/ocman/ocman/internal/pluginsmod"
)

func TestPluginSessionBindingResolvesEverySegmentToPublicAndActive(t *testing.T) {
	srv, _ := newSessionsTestServer(t)
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const binding = "ocm_00000000-0000-4000-8000-000000000002"
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count,pending) VALUES(?,0,?,'old',0,1,''),(?,1,?,'test',0,NULL,'')`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	want := pluginsmod.SessionBinding{PublicPlatform: "old", PublicSession: root, Platform: "test", Session: binding}
	for _, in := range [][2]string{{"old", root}, {"test", binding}} {
		got, err := srv.pluginSessionBinding(t.Context(), in[0], in[1])
		if err != nil || got != want {
			t.Fatalf("binding(%v) = %+v %v", in, got, err)
		}
	}
	if _, err := srv.pluginSessionBinding(t.Context(), "r-machine:test", binding); err == nil {
		t.Fatal("another owner resolved the conversation")
	}
	const plain = "ocm_00000000-0000-4000-8000-000000000003"
	if got, err := srv.pluginSessionBinding(t.Context(), "test", plain); err != nil || got.Session != plain || got.PublicSession != plain {
		t.Fatalf("unswitched session = %+v %v", got, err)
	}
}
