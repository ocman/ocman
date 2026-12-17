package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/remote"
)

func TestHandleCapabilities_ParallelRemoteProbesWithIndependentTimeouts(t *testing.T) {
	origCtx := capabilitiesPluginContext
	var cancelSlowMu sync.Mutex
	var cancelSlow context.CancelFunc
	capabilitiesPluginContext = func(parent context.Context, ownerID string) (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithTimeout(parent, 2*time.Second)
		if ownerID == "slow-owner" {
			cancelSlowMu.Lock()
			cancelSlow = cancel
			cancelSlowMu.Unlock()
		}
		return ctx, cancel
	}
	t.Cleanup(func() { capabilitiesPluginContext = origCtx })

	hub := newPluginManagementTest(t).s
	hub.registry = platforms.NewRegistry()

	host := local.New(local.Deps{})
	mgr := remote.NewManager(platforms.NewRegistry(), hostsvc.NewRouter(host), hub.stateDB, "opencode")
	hub.SetRemoteManager(mgr)
	t.Cleanup(mgr.Stop)

	var inFlight atomic.Int32
	bothInFlight := make(chan struct{})
	slowExpired := make(chan struct{})
	startRemote := func(instanceID string, handler remote.PluginHandler) {
		t.Helper()
		reg := platforms.NewRegistry()
		reg.Register(canonicalFake{&fakePlatform{PlatformID: "opencode"}})
		enableRemoteOwner(t, reg)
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
			if inFlight.Add(1) == 2 {
				close(bothInFlight)
			}
			// Wait until both probes are in flight concurrently before expiring
			// slow-owner's per-owner context; serial execution cannot pass.
			select {
			case <-bothInFlight:
			case <-ctx.Done():
				return remote.PluginResponse{}
			}
			cancelSlowMu.Lock()
			cancel := cancelSlow
			cancelSlowMu.Unlock()
			if cancel != nil {
				cancel()
			}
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
			if inFlight.Add(1) == 2 {
				close(bothInFlight)
			}
			// Wait until both probes overlap AND slow-owner's deadline has
			// expired before answering, proving concurrent fan-out with
			// independent per-owner deadlines.
			select {
			case <-bothInFlight:
			case <-ctx.Done():
				return remote.PluginResponse{}
			}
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
	if _, ok := got["fast-owner"]; !ok {
		t.Fatalf("fast-owner missing from response: %v", got)
	}
	if _, ok := got["slow-owner"]; !ok {
		t.Fatalf("slow-owner missing from response: %v", got)
	}
	if !got["fast-owner"] {
		t.Fatalf("fast-owner PluginManagement = false, want true (all: %v)", got)
	}
	if got["slow-owner"] {
		t.Fatalf("slow-owner PluginManagement = true, want false after timeout (all: %v)", got)
	}
}
