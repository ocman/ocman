package server

import (
	"context"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/prworkflow"
)

func TestPRConversationAndExecutionFollowActiveBinding(t *testing.T) {
	srv, _ := newSessionsTestServer(t)
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const binding = "ocm_00000000-0000-4000-8000-000000000002"
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count,pending) VALUES(?,0,?,'old',0,1,''),(?,1,?,'test',0,NULL,'')`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	for _, in := range [][2]string{{"old", root}, {"test", binding}} {
		platform, id, err := srv.prConversation(t.Context(), in[0], in[1])
		if err != nil || platform != "test" || id != root {
			t.Fatalf("conversation(%v) = %s %s %v", in, platform, id, err)
		}
	}
	if _, _, err := srv.prConversation(t.Context(), "r-machine:test", binding); err == nil {
		t.Fatal("another owner resolved the conversation")
	}
	const plain = "ocm_00000000-0000-4000-8000-000000000003"
	if platform, id, err := srv.prConversation(t.Context(), "test", plain); err != nil || platform != "test" || id != plain {
		t.Fatalf("unswitched conversation = %s %s %v", platform, id, err)
	}
	if got, err := srv.prExecution(t.Context(), prworkflow.Target{Platform: "test", SessionID: root}); err != nil || got != binding {
		t.Fatalf("execution = %q %v", got, err)
	}
	// A link written through the earlier platform names the same execution.
	if got, err := srv.prExecution(t.Context(), prworkflow.Target{Platform: "old", SessionID: root}); err != nil || got != binding {
		t.Fatalf("execution through the earlier platform = %q %v", got, err)
	}
	if got, err := srv.prExecution(t.Context(), prworkflow.Target{Platform: "test", SessionID: plain}); err != nil || got != "" {
		t.Fatalf("unswitched execution = %q %v", got, err)
	}
}

func TestPRConversationDoesNotWaitForTheWriter(t *testing.T) {
	srv, _ := newSessionsTestServer(t)
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const binding = "ocm_00000000-0000-4000-8000-000000000002"
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count,pending) VALUES(?,0,?,'old',0,1,''),(?,1,?,'test',0,NULL,'')`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	// A switch transaction holds the single writer connection.
	tx, err := srv.stateDB.SQL().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE session_segment SET pending='held' WHERE root=?`, root); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, id := range []string{binding, "ocm_00000000-0000-4000-8000-000000000003"} {
		if _, _, err := srv.prConversation(ctx, "test", id); err != nil {
			t.Fatalf("snapshot lookup for %s waited on the writer: %v", id, err)
		}
	}
}
