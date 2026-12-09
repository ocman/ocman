package antigravity

import (
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/testutil"
)

func TestDrainingSupervisorFallsBackToHistoryForStatusReads(t *testing.T) {
	p, _ := newTestPlatform(t)
	seedConversation(t, p.runtime.root, managedID, "Managed")
	bindTestConversation(t, p)
	ctx := t.Context()
	aborted := make(chan struct{}, 1)
	listen, err := net.Listen("unix", filepath.Join(testutil.ShortTempDir(t, "agd-"), "s"))
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /hello":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(providerprotocol.Hello{ProtocolVersion: providerprotocol.CurrentVersion, PlatformID: ID, CLIVersion: "old", Capabilities: providerprotocol.Capabilities{Capabilities: p.Capabilities()}})
		case "POST /sessions/" + managedID + "/abort":
			aborted <- struct{}{}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})}
	go func() { _ = server.Serve(listen) }()
	t.Cleanup(func() { _ = server.Close() })
	if _, err := p.runtime.attach(ctx, "unix://"+listen.Addr().String(), true, false); err != nil {
		t.Fatal(err)
	}
	if rows, err := p.Sessions(ctx, "", 0); err != nil || len(rows) != 0 {
		t.Fatalf("draining runtime inventory: %+v %v", rows, err)
	}
	life, err := p.SessionLifecycle(ctx, managedID)
	if err != nil || life.Status != db.StatusDone || life.ReadOnly || life.LatestMessageRole != "user" {
		t.Fatalf("draining lifecycle: %+v %v", life, err)
	}
	if err := p.Abort(ctx, platforms.AbortRequest{SessionID: managedID}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-aborted:
	default:
		t.Fatal("abort was not routed to the draining supervisor")
	}
}
