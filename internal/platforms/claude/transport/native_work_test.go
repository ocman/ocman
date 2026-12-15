package claudecode

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor/providertest"
)

func nativeWorkAdapter(t *testing.T, nativeWork bool, handler http.HandlerFunc) *provider.Adapter {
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
	a, err := provider.New(t.Context(), socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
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
