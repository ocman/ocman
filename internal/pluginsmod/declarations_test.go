package pluginsmod

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/remote"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

func TestPluginDeclarationListingsIgnoreUnrelatedCatalogWork(t *testing.T) {
	db := statetest.Open(t, Schema)
	m := NewModule(Deps{Store: db})
	d := uiTestDescription()
	d.Capabilities = append(d.Capabilities, plugins.PaneCapability)
	d.RequestedGrants = append(d.RequestedGrants, plugins.PaneProjectGrant)
	d.Panes = []plugins.PaneDescriptor{{ID: "items", Label: "Items"}}
	for _, id := range []string{"org.example.broken", "org.example.disabled", "org.example.healthy"} {
		d.ID = id
		if err := db.DiscoverPlugin(t.Context(), d, "/bin/"+id, strings.Repeat("a", 64), nil); err != nil {
			t.Fatal(err)
		}
		if id != "org.example.disabled" {
			if err := db.SetPluginEnabled(t.Context(), id, true, d.RequestedGrants); err != nil {
				t.Fatal(err)
			}
		}
	}
	endpoints := []struct {
		url string
		h   http.HandlerFunc
	}{
		{"/api/plugins/ui", m.handlePluginUIs},
		{"/api/plugins/panes?ownerId=local", m.handlePluginPanes},
	}
	check := func(h http.HandlerFunc, url string, count int) error {
		w := serve(h, http.MethodGet, url, "", nil)
		var got []struct{ PluginID string }
		if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil || len(got) != count || got[count-1].PluginID != d.ID {
			return fmt.Errorf("listing %s: %d %s", url, w.Code, w.Body)
		}
		return nil
	}
	// An unreadable secret snapshot in a disabled installation must not affect
	// navigation; a bad declaration in an enabled one must not hide good rows.
	if _, err := db.SQL().ExecContext(t.Context(), `UPDATE plugin_registration SET secret_file='missing.json' WHERE id='org.example.disabled'`); err != nil {
		t.Fatal(err)
	}
	t.Run("missing_secret_snapshot", func(t *testing.T) {
		for _, ep := range endpoints {
			if err := check(ep.h, ep.url, 2); err != nil {
				t.Error(err)
			}
		}
	})
	if _, err := db.SQL().ExecContext(t.Context(), `UPDATE plugin_registration SET secret_file='' WHERE id='org.example.disabled'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL().ExecContext(t.Context(), `UPDATE plugin_registration SET grants_json='{' WHERE id='org.example.broken'`); err != nil {
		t.Fatal(err)
	}
	for _, ep := range endpoints {
		t.Run(ep.url, func(t *testing.T) {
			t.Run("partial", func(t *testing.T) {
				if err := check(ep.h, ep.url, 1); err != nil {
					t.Error(err)
				}
			})
			t.Run("busy_lifecycle_and_writer", func(t *testing.T) {
				writer, err := db.SQL().Conn(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				m.mu.Lock()
				done := make(chan error, 1)
				go func() { done <- check(ep.h, ep.url, 1) }()
				select {
				case err := <-done:
					m.mu.Unlock()
					_ = writer.Close()
					if err != nil {
						t.Error(err)
					}
				case <-time.After(time.Second):
					m.mu.Unlock()
					_ = writer.Close()
					<-done
					t.Fatal("listing waited for the plugin lifecycle lock or writer connection")
				}
			})
		})
	}
}

type declarationRemotes struct {
	Remotes
	call func(context.Context, string, remote.PluginRequest) (remote.PluginResponse, error)
}

func (r declarationRemotes) PluginOperation(ctx context.Context, owner string, req remote.PluginRequest) (remote.PluginResponse, error) {
	return r.call(ctx, owner, req)
}

func TestPluginPaneDeclarationOwnerRouting(t *testing.T) {
	db := statetest.Open(t, Schema)
	d := uiTestDescription()
	d.Capabilities = append(d.Capabilities, plugins.PaneCapability)
	d.RequestedGrants = append(d.RequestedGrants, plugins.PaneProjectGrant)
	d.Panes = []plugins.PaneDescriptor{{ID: "items", Label: "Items"}}
	if err := db.DiscoverPlugin(t.Context(), d, "/bin/plugin", strings.Repeat("a", 64), nil); err != nil {
		t.Fatal(err)
	}
	if err := db.SetPluginEnabled(t.Context(), d.ID, true, d.RequestedGrants); err != nil {
		t.Fatal(err)
	}
	ownerModule := NewModule(Deps{Store: db})
	m := NewModule(Deps{Remotes: func() Remotes {
		return declarationRemotes{call: func(ctx context.Context, owner string, req remote.PluginRequest) (remote.PluginResponse, error) {
			if req.Operation != "catalog" || !req.Read {
				t.Errorf("unexpected catalog request: %+v", req)
			}
			if _, ok := ctx.Deadline(); !ok {
				t.Error("owner RPC had no deadline")
			}
			switch owner {
			case "current":
				return ownerModule.RemoteOperation(ctx, req), nil
			case "legacy":
				// Simulate older owners ignoring the read mode and returning
				// their full catalog in the same envelope.
				req.Read = false
				return ownerModule.RemoteOperation(ctx, req), nil
			case "stalled":
				<-ctx.Done()
				return remote.PluginResponse{}, ctx.Err()
			default:
				return remote.PluginResponse{}, platforms.ErrRemoteOffline
			}
		}}
	}})
	for _, owner := range []string{"current", "legacy"} {
		w := serve(m.handlePluginPanes, http.MethodGet, "/api/plugins/panes?ownerId="+owner, "", nil)
		var got []listedPluginPane
		if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil || len(got) != 1 || got[0].OwnerID != owner || got[0].PluginID != d.ID {
			t.Errorf("%s panes: %d %s", owner, w.Code, w.Body)
		}
	}
	if w := serve(m.handlePluginPanes, http.MethodGet, "/api/plugins/panes?ownerId=offline", "", nil); w.Code != http.StatusServiceUnavailable {
		t.Errorf("offline panes: %d %s", w.Code, w.Body)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	w := httptest.NewRecorder()
	m.handlePluginPanes(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/plugins/panes?ownerId=stalled", nil))
	if w.Code != http.StatusGatewayTimeout {
		t.Errorf("stalled owner: %d %s", w.Code, w.Body)
	}
}

func TestPluginDeclarationListingStoreFailure(t *testing.T) {
	db, err := state.Open(statetest.Path(t, Schema), Schema)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	m := NewModule(Deps{Store: db})
	w := serve(m.handlePluginUIs, http.MethodGet, "/api/plugins/ui", "", nil)
	if w.Code != http.StatusInternalServerError || strings.TrimSpace(w.Body.String()) != `{"error":{"category":"internal"}}` {
		t.Errorf("store failure: %d %s", w.Code, w.Body)
	}
}
