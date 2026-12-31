package antigravity

import (
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/owned"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2/statev2test"
	"github.com/ocman/ocman/internal/testutil"
	"github.com/ocman/ocman/internal/worktreecleanup"
)

func setWorkspaces(t *testing.T, root, id, workspaces string) {
	t.Helper()
	c, err := sql.Open("sqlite", filepath.Join(root, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Exec(`UPDATE conversation_summaries SET workspace_uris = ? WHERE conversation_id = ?`, workspaces, id); err != nil {
		t.Fatal(err)
	}
}

// Antigravity being connected must not keep the checkout of another platform's
// failed launch, and its own sessions must still protect theirs.
func TestAntigravityInventoryAdmitsRollbackOfAnUnusedCheckout(t *testing.T) {
	p, external := newTestPlatform(t)
	p.runtime.Slot.Wait()
	seedConversation(t, external, standaloneID, "Standalone")
	setWorkspaces(t, external, standaloneID, `["file:///workspace","file:///second"]`)
	catalog, err := sessioncatalog.New(statetest.Open(t, sessioncatalog.Schema))
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := owned.New(t.Context(), p, catalog, statev2test.Open(t), "owner")
	if err != nil {
		t.Fatal(err)
	}
	store, err := state.Open(statetest.Path(t), worktreecleanup.Schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	other := &platformtest.Fake{PlatformID: "fake"}
	m := worktreecleanup.New(worktreecleanup.Deps{Store: store, Entries: func() []platforms.RegistryEntry {
		return []platforms.RegistryEntry{{Key: "fake", Platform: other}, {Key: "cnx_agy", Platform: adapter}}
	}})
	for path, admitted := range map[string]bool{"/unused": true, "/workspace": false, "/second": false} {
		_, release, err := m.AdmitRollback(t.Context(), path)
		if (err == nil) != admitted {
			t.Errorf("%s: %v, want admitted %v", path, err, admitted)
		}
		if err == nil {
			release()
		}
	}
}

func TestWorktreeRuntimeSessions(t *testing.T) {
	inventory := func(t *testing.T, p *Platform) map[string]string {
		t.Helper()
		rows, err := p.WorktreeRuntimeSessions(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		dirs := map[string]string{}
		for _, row := range rows {
			dirs[row.ID] += row.Directory
		}
		return dirs
	}
	t.Run("never used", func(t *testing.T) {
		p, _ := newTestPlatform(t)
		p.runtime.Slot.Wait()
		if got := inventory(t, p); len(got) != 0 {
			t.Fatalf("inventory = %v", got)
		}
	})
	t.Run("both stores", func(t *testing.T) {
		p, external := newTestPlatform(t)
		p.runtime.Slot.Wait()
		seedConversation(t, p.runtime.Root, managedID, "Private")
		seedConversation(t, external, managedID, "Copy")
		setWorkspaces(t, external, managedID, `["file:///copy"]`)
		seedConversation(t, external, standaloneID, "Standalone")
		setWorkspaces(t, external, standaloneID, "")
		// A copied conversation can use either directory.
		if got := inventory(t, p); got[managedID] != "/workspace/copy" || got[standaloneID] != "" || len(got) != 2 {
			t.Fatalf("inventory = %v", got)
		}
		life, err := p.WorktreeRuntimeLifecycle(t.Context(), managedID)
		if err != nil || life.Directory != "/workspace" || life.Status != db.StatusDone || life.LatestMessageRole != "user" {
			t.Fatalf("lifecycle = %+v, %v", life, err)
		}
		if _, err := p.WorktreeRuntimeLifecycle(t.Context(), "missing"); err == nil {
			t.Fatal("unknown session has a lifecycle")
		}
	})
	t.Run("session without a saved conversation", func(t *testing.T) {
		p, _ := newTestPlatform(t)
		p.runtime.Slot.Wait()
		seedConversation(t, p.runtime.Root, standaloneID, "Other")
		bindTestConversation(t, p)
		if got := inventory(t, p); got[managedID] != "/workspace" {
			t.Fatalf("inventory = %v", got)
		}
	})
	t.Run("running session", func(t *testing.T) {
		p, _ := newTestPlatform(t)
		p.runtime.Slot.Wait()
		seedConversation(t, p.runtime.Root, managedID, "Private")
		listen, err := net.Listen("unix", filepath.Join(testutil.ShortTempDir(t, "agc-"), "s"))
		if err != nil {
			t.Fatal(err)
		}
		server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/hello":
				_ = json.NewEncoder(w).Encode(providerprotocol.Hello{ProtocolVersion: providerprotocol.CurrentVersion, PlatformID: ID, CLIVersion: "test", Capabilities: providerprotocol.Capabilities{Capabilities: p.Capabilities()}})
			case "/sessions":
				_ = json.NewEncoder(w).Encode([]db.Session{{ID: managedID, Directory: "/workspace", Status: db.StatusBusy, TimeUpdated: time.Now().UnixMilli()}, {ID: "fresh", Directory: "/fresh"}})
			default:
				http.NotFound(w, r)
			}
		})}
		go func() { _ = server.Serve(listen) }()
		t.Cleanup(func() { _ = server.Close() })
		if _, err := p.runtime.Attach(t.Context(), "unix://"+listen.Addr().String(), false, true); err != nil {
			t.Fatal(err)
		}
		if got := inventory(t, p); got["fresh"] != "/fresh" || got[managedID] != "/workspace" {
			t.Fatalf("inventory = %v", got)
		}
	})
}

// An unknown inventory is an error, never an empty one.
func TestWorktreeRuntimeSessionsFailClosed(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, p *Platform, external string){
		"history-only platform": func(_ *testing.T, p *Platform, _ string) { p.Runtime.Close(); p.runtime = nil },
		"closed supervisor":     func(_ *testing.T, p *Platform, _ string) { p.Runtime.Close() },
		"missing private store": func(t *testing.T, p *Platform, _ string) { bindTestConversation(t, p) },
		"unreadable summary": func(t *testing.T, _ *Platform, external string) {
			seedConversation(t, external, standaloneID, "Standalone")
			setWorkspaces(t, external, standaloneID, "not a list")
		},
		"remote additional workspace": func(t *testing.T, _ *Platform, external string) {
			seedConversation(t, external, standaloneID, "Standalone")
			setWorkspaces(t, external, standaloneID, `["file:///workspace","ssh://host/repo"]`)
		},
		"emptied standalone store": func(t *testing.T, p *Platform, external string) {
			seedConversation(t, external, standaloneID, "Standalone")
			if _, err := p.WorktreeRuntimeSessions(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(external); err != nil {
				t.Fatal(err)
			}
		},
		"unreadable binding": func(t *testing.T, p *Platform, _ string) {
			seedConversation(t, p.runtime.Root, managedID, "Private")
			bindTestConversation(t, p)
			matches, err := filepath.Glob(filepath.Join(p.runtime.StateDir, "managed-*", managedID+".json"))
			if err != nil || len(matches) != 1 {
				t.Fatalf("binding: %v %v", matches, err)
			}
			if err := os.WriteFile(matches[0], []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, external := newTestPlatform(t)
			p.runtime.Slot.Wait()
			damage(t, p, external)
			if rows, err := p.WorktreeRuntimeSessions(t.Context()); err == nil {
				t.Fatalf("inventory = %+v", rows)
			}
		})
	}
}
