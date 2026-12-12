package antigravity

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/testutil"
)

// reloadIdle is how reload and detach gates read an integration's idleness.
func reloadIdle(ctx context.Context, p platforms.Integration) (bool, error) {
	if reader, ok := p.(platforms.ReloadIdleReader); ok {
		return reader.ReloadIdle(ctx)
	}
	rows, err := p.Sessions(ctx, "", 0)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if platforms.ReloadSessionActive(row) {
			return false, nil
		}
	}
	return true, nil
}

// serveReloadSupervisor serves an idle runtime session, optionally with a
// pending permission prompt.
func serveReloadSupervisor(t *testing.T, p *Platform, pending bool) string {
	t.Helper()
	listen, err := net.Listen("unix", filepath.Join(testutil.ShortTempDir(t, "agr-"), "s"))
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var data any = []platforms.LivePrompt{}
		switch r.Method + " " + r.URL.Path {
		case "GET /hello":
			data = providerprotocol.Hello{ProtocolVersion: providerprotocol.CurrentVersion, PlatformID: ID, CLIVersion: "test", Capabilities: providerprotocol.Capabilities{Capabilities: p.Capabilities()}}
		case "GET /sessions":
			data = []db.Session{{ID: managedID, Directory: "/workspace", Status: db.StatusDone}}
		case "GET /permissions":
			if pending {
				data = []platforms.LivePrompt{{"id": "p", "sessionID": managedID, "permission": "bash", "patterns": []string{"ls"}}}
			}
		case "GET /questions":
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(data)
	})}
	go func() { _ = server.Serve(listen) }()
	t.Cleanup(func() { _ = server.Close() })
	return "unix://" + listen.Addr().String()
}

func persistSupervisor(t *testing.T, p *Platform, endpoint string) {
	t.Helper()
	identity := sha256.Sum256([]byte(p.runtime.manager.Runtime.Identity()))
	if err := p.runtime.manager.State.UpsertManagedProvider(t.Context(), ID, p.runtime.root, state.ManagedInstance{
		RuntimeID: fmt.Sprintf("antigravity-test-%x-existing", identity[:3]), Endpoint: endpoint, Kind: ocruntime.KindProviderTmux,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestReloadIdleFailsClosedForUnattachedOrRecoveringSupervisor(t *testing.T) {
	t.Run("no supervisor", func(t *testing.T) {
		p, _ := newTestPlatform(t)
		p.runtime.slot.Wait()
		if idle, err := reloadIdle(t.Context(), p); err != nil || !idle {
			t.Fatalf("no supervisor: %v %v", idle, err)
		}
	})
	t.Run("recovery in progress", func(t *testing.T) {
		p, _ := newTestPlatform(t)
		holdEnsure(t, p)
		if idle, err := reloadIdle(t.Context(), p); err == nil && idle {
			t.Fatal("reload proceeded while recovery held the supervisor")
		}
	})
	t.Run("persisted but not attached", func(t *testing.T) {
		p, _ := newTestPlatform(t)
		// Startup recovery is the only goroutine yet; it found no supervisor.
		p.runtime.slot.Wait()
		persistSupervisor(t, p, serveReloadSupervisor(t, p, true))
		if idle, err := reloadIdle(t.Context(), p); err == nil && idle {
			t.Fatal("reload ignored a pending prompt on an unattached supervisor")
		}
	})
	t.Run("persisted unreachable", func(t *testing.T) {
		p, _ := newTestPlatform(t)
		p.runtime.slot.Wait()
		persistSupervisor(t, p, "unix://"+filepath.Join(testutil.ShortTempDir(t, "agu-"), "s"))
		if idle, err := reloadIdle(t.Context(), p); err != nil || !idle {
			t.Fatalf("dead persisted supervisor: %v %v", idle, err)
		}
	})
	t.Run("draining", func(t *testing.T) {
		p, _ := newTestPlatform(t)
		p.runtime.slot.Wait()
		endpoint := serveReloadSupervisor(t, p, false)
		persistSupervisor(t, p, endpoint)
		if _, err := p.runtime.attach(t.Context(), endpoint, true, false); err != nil {
			t.Fatal(err)
		}
		holdEnsure(t, p)
		if idle, err := reloadIdle(t.Context(), p); err == nil && idle {
			t.Fatal("reload proceeded while a supervisor drains")
		}
	})
	// A cancelled replacement leaves the old supervisor attached as draining.
	// Once the ensure gate is free, its actual state decides.
	for _, pending := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancelled replacement pending=%v", pending), func(t *testing.T) {
			p, _ := newTestPlatform(t)
			p.runtime.slot.Wait()
			endpoint := serveReloadSupervisor(t, p, pending)
			persistSupervisor(t, p, endpoint)
			if _, err := p.runtime.attach(t.Context(), endpoint, true, true); err != nil {
				t.Fatal(err)
			}
			if idle, err := reloadIdle(t.Context(), p); err != nil || idle == pending {
				t.Fatalf("after cancelled replacement: idle=%v err=%v", idle, err)
			}
		})
	}
	t.Run("cancelled replacement after stop", func(t *testing.T) {
		p, _ := newTestPlatform(t)
		p.runtime.slot.Wait()
		if _, err := p.runtime.attach(t.Context(), serveReloadSupervisor(t, p, false), true, true); err != nil {
			t.Fatal(err)
		}
		// The drained supervisor was stopped; its successor never answered.
		persistSupervisor(t, p, "unix://"+filepath.Join(testutil.ShortTempDir(t, "agu-"), "s"))
		if idle, err := reloadIdle(t.Context(), p); err != nil || !idle {
			t.Fatalf("dead successor: idle=%v err=%v", idle, err)
		}
	})
	for _, pending := range []bool{false, true} {
		t.Run(fmt.Sprintf("attached pending=%v", pending), func(t *testing.T) {
			p, _ := newTestPlatform(t)
			// Startup recovery holds the ensure lock; reload is correctly
			// not idle until it finishes.
			p.runtime.slot.Wait()
			endpoint := serveReloadSupervisor(t, p, pending)
			persistSupervisor(t, p, endpoint)
			if _, err := p.runtime.attach(t.Context(), endpoint, false, true); err != nil {
				t.Fatal(err)
			}
			idle, err := reloadIdle(t.Context(), p)
			if err != nil || idle == pending {
				t.Fatalf("attached supervisor: idle=%v err=%v", idle, err)
			}
		})
	}
}
