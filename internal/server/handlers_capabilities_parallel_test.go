package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/remote"
)

func TestHandleCapabilities_ParallelRemoteProbesWithIndependentTimeouts(t *testing.T) {
	origCtx := capabilitiesPluginContext
	capabilitiesPluginContext = func(parent context.Context, ownerID string) (context.Context, context.CancelFunc) {
		if ownerID == "slow-owner" {
			return context.WithTimeout(parent, 50*time.Millisecond)
		}
		return context.WithTimeout(parent, 2*time.Second)
	}
	t.Cleanup(func() { capabilitiesPluginContext = origCtx })

	hub := newPluginManagementTest(t).s
	hub.registry = platforms.NewRegistry()

	host := local.New(local.Deps{})
	mgr := remote.NewManager(platforms.NewRegistry(), hostsvc.NewRouter(host), hub.stateDB, "opencode")
	hub.SetRemoteManager(mgr)
	t.Cleanup(mgr.Stop)

	slowExpired := make(chan struct{})
	startRemote := func(instanceID string, handler remote.PluginHandler) {
		t.Helper()
		reg := platforms.NewRegistry()
		reg.Register(&fakePlatform{PlatformID: "opencode"})
		svc := remote.NewServer(reg, local.New(local.Deps{}), instanceID, "test").UsePlugins(handler)
		ln, err := remote.NewListener(remote.ListenConfig{Addr: "127.0.0.1:0", Token: "tok", TrustedOverlay: true}, svc)
		if err != nil {
			t.Fatalf("listen %s: %v", instanceID, err)
		}
		go func() { _ = ln.Serve() }()
		t.Cleanup(ln.Stop)
		if _, err := mgr.Add(t.Context(), "grpc://"+ln.Addr(), "tok", instanceID); err != nil {
			t.Fatalf("add %s: %v", instanceID, err)
		}
		hub.router().RegisterRemote(instanceID, local.New(local.Deps{}))
		deadline := time.Now().Add(5 * time.Second)
		for {
			resp := hub.routePluginOperation(t.Context(), instanceID, remote.PluginRequest{Operation: "catalog"})
			if resp.Error == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("remote %s did not connect: %v", instanceID, resp.Error)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	startRemote("slow-owner", func(ctx context.Context, req remote.PluginRequest) remote.PluginResponse {
		if req.Operation == "available" {
			<-ctx.Done()
			select {
			case <-slowExpired:
			default:
				close(slowExpired)
			}
			return remote.PluginResponse{}
		}
		return remote.PluginResponse{Value: []byte("[]")}
	})
	startRemote("fast-owner", func(ctx context.Context, req remote.PluginRequest) remote.PluginResponse {
		if req.Operation == "available" {
			// Wait until slow-owner's deadline has actually expired before
			// answering, proving fast-owner has an independent deadline rather
			// than sharing one with slow-owner.
			select {
			case <-slowExpired:
			case <-ctx.Done():
				return remote.PluginResponse{}
			}
			return remote.PluginResponse{Value: []byte("true")}
		}
		return remote.PluginResponse{Value: []byte("[]")}
	})

	w := httptest.NewRecorder()
	hub.handleCapabilities(w, httptest.NewRequest(http.MethodGet, "/api/capabilities", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}

	var response struct {
		Hosts []hostCapabilityEntry `json:"hosts"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	got := map[string]bool{}
	for _, h := range response.Hosts {
		got[h.RemoteID] = h.PluginManagement
	}
	if !got["fast-owner"] {
		t.Fatalf("fast-owner PluginManagement = false, want true (all: %v)", got)
	}
	if got["slow-owner"] {
		t.Fatalf("slow-owner PluginManagement = true, want false after timeout (all: %v)", got)
	}
}
