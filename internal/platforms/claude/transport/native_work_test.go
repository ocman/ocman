package claudecode

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	hostlocal "github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor/providertest"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

func nativeWorkAdapter(t *testing.T, nativeWork bool, handler http.HandlerFunc) *provider.Adapter {
	t.Helper()
	a, err := provider.New(t.Context(), nativeWorkSupervisor(t, nativeWork, handler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

// nativeWorkSupervisor serves a fake supervisor and returns its socket.
func nativeWorkSupervisor(t *testing.T, nativeWork bool, handler http.HandlerFunc) string {
	t.Helper()
	socket := filepath.Join(providertest.Directory(t), "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hello" {
			_ = json.NewEncoder(w).Encode(providerprotocol.Hello{ProtocolVersion: providerprotocol.CurrentVersion, PlatformID: "claudecode", CLIVersion: "test",
				Capabilities: providerprotocol.Capabilities{NativeWork: nativeWork}})
			return
		}
		handler(w, r)
	})}
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })
	return socket
}

// A session's schedules are read from and stopped by the supervisor that runs
// it, never the browsing supervisor.
func TestNativeWorkRoutesToOwningSupervisor(t *testing.T) {
	var stopped []string
	owner := nativeWorkAdapter(t, true, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/sessions/s/native-work" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`[{"id":"cron:a1","kind":"schedule","description":"check","when":"cron * * * * *, recurring"}]`))
		case r.URL.Path == "/sessions/s/native-work" && r.Method == http.MethodPost:
			var req providerprotocol.StopNativeWorkRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			stopped = req.IDs
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	browser := nativeWorkAdapter(t, true, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("browsing supervisor reached: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	})
	p := &claudePlatform{Adapter: browser, projects: &claudeProjects{
		roots:    map[string]*claudeProject{"/repo": {watched: watched{adapter: owner}}},
		sessions: map[string]*provider.Adapter{"s": owner},
	}}
	work, err := p.NativeWork(t.Context(), "s")
	if err != nil || len(work) != 1 || work[0].ID != "cron:a1" || work[0].Kind != "schedule" {
		t.Fatalf("work = %+v %v", work, err)
	}
	if err := p.StopNativeWork(t.Context(), "s", []string{"cron:a1"}); err != nil || !slices.Equal(stopped, []string{"cron:a1"}) {
		t.Fatalf("stop = %v, ids %v", err, stopped)
	}
}

// A supervisor from before native work reporting cannot account for its
// schedules, so the switch must not read it as having none.
func TestNativeWorkFailsClosedOnOlderSupervisor(t *testing.T) {
	old := nativeWorkAdapter(t, false, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("older supervisor reached: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotImplemented)
	})
	p := &claudePlatform{Adapter: old, projects: &claudeProjects{
		roots:    map[string]*claudeProject{"/repo": {watched: watched{adapter: old}}},
		sessions: map[string]*provider.Adapter{"s": old},
	}}
	if work, err := p.NativeWork(t.Context(), "s"); !errors.Is(err, platforms.ErrUnsupported) || work != nil {
		t.Fatalf("work = %+v %v", work, err)
	}
	if err := p.StopNativeWork(t.Context(), "s", []string{"claude-process"}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("stop = %v", err)
	}
	if err := p.StopNativeWork(t.Context(), "s", nil); err != nil {
		t.Fatalf("stopping nothing = %v", err)
	}
}

// During reattachment the session's recorded supervisor is not attached yet.
// The browsing supervisor advertises native work but runs no child, so its
// empty list would let a switch proceed: native work is read from the
// persisted owner, or fails closed while that owner cannot be reached.
func TestNativeWorkProbesAnUnattachedPersistedOwner(t *testing.T) {
	const root = "/repo"
	statePath := filepath.Join(t.TempDir(), "claude-sessions.json")
	raw, _ := json.Marshal(map[string]any{"s": map[string]any{"directory": root, "projectRoot": root, "started": true}})
	if err := os.WriteFile(statePath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var stopped []string
	owner := nativeWorkSupervisor(t, true, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/sessions/s/native-work" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`[{"id":"claude-process","kind":"loop","description":"running"}]`))
		case r.URL.Path == "/sessions/s/native-work" && r.Method == http.MethodPost:
			var req providerprotocol.StopNativeWorkRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			stopped = req.IDs
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/sessions" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`[]`))
		default:
			t.Errorf("unexpected owner route %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	browser := nativeWorkAdapter(t, true, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("browsing supervisor reached: %s %s", r.Method, r.URL.Path)
		_, _ = w.Write([]byte(`[]`))
	})
	platform := func(t *testing.T, endpoint string) *claudePlatform {
		store := statetest.Open(t)
		if endpoint != "" {
			if err := store.UpsertManagedProvider(t.Context(), "claudecode", root, state.ManagedInstance{Endpoint: endpoint}); err != nil {
				t.Fatal(err)
			}
		}
		return &claudePlatform{Adapter: browser, projects: &claudeProjects{statePath: statePath, roots: map[string]*claudeProject{},
			attached: make(chan struct{}), mgr: &hostlocal.ProviderManager{State: store, Runtime: ocruntime.NewBackendRuntime("claudecode", "", "")}}}
	}

	t.Run("live owner", func(t *testing.T) {
		p := platform(t, "unix://"+owner)
		work, err := p.NativeWork(t.Context(), "s")
		if err != nil || len(work) != 1 || work[0].ID != "claude-process" {
			t.Fatalf("work = %+v %v", work, err)
		}
		if err := p.StopNativeWork(t.Context(), "s", []string{"claude-process"}); err != nil || !slices.Equal(stopped, []string{"claude-process"}) {
			t.Fatalf("stop = %v, ids %v", err, stopped)
		}
	})
	t.Run("unreachable owner", func(t *testing.T) {
		p := platform(t, "unix://"+filepath.Join(t.TempDir(), "gone"))
		if work, err := p.NativeWork(t.Context(), "s"); !errors.Is(err, platforms.ErrPlatformUnreachable) || work != nil {
			t.Fatalf("work = %+v %v", work, err)
		}
		if err := p.StopNativeWork(t.Context(), "s", []string{"claude-process"}); !errors.Is(err, platforms.ErrPlatformUnreachable) {
			t.Fatalf("stop = %v", err)
		}
	})
	t.Run("unreadable supervisor record", func(t *testing.T) {
		p := platform(t, "")
		store := statetest.Open(t)
		_ = store.Close()
		p.projects.mgr.State = store
		if _, err := p.NativeWork(t.Context(), "s"); !errors.Is(err, platforms.ErrPlatformUnreachable) {
			t.Fatalf("closed state = %v", err)
		}
		p.projects.mgr = nil
		if _, err := p.NativeWork(t.Context(), "s"); !errors.Is(err, platforms.ErrPlatformUnreachable) {
			t.Fatalf("no supervisor manager = %v", err)
		}
	})
	t.Run("no supervisor recorded", func(t *testing.T) {
		p := platform(t, "")
		if work, err := p.NativeWork(t.Context(), "s"); err != nil || len(work) != 0 {
			t.Fatalf("work = %+v %v", work, err)
		}
		if err := p.StopNativeWork(t.Context(), "s", []string{"claude-process"}); err != nil {
			t.Fatalf("stop = %v", err)
		}
	})
	t.Run("session ocman never ran", func(t *testing.T) {
		p := platform(t, "unix://"+owner)
		if work, err := p.NativeWork(t.Context(), "external"); err != nil || len(work) != 0 {
			t.Fatalf("work = %+v %v", work, err)
		}
		if err := p.StopNativeWork(t.Context(), "external", []string{"claude-process"}); err != nil {
			t.Fatalf("stop = %v", err)
		}
	})
}
