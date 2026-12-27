package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	hostlocal "github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/projectsmod"
	"github.com/ocman/ocman/internal/remote"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestRemoteProjectMachinesKeepEveryConfiguredRemote(t *testing.T) {
	published := func(localID int64) (hostsvc.Host, string, bool) {
		switch localID {
		case 1, 9:
			return machineTestHost{}, map[int64]string{1: "box", 9: "sick"}[localID], true
		case 6:
			// Reconnected to another instance after the status list was read.
			return machineTestHost{}, "new", true
		}
		return nil, "", false
	}
	connected := string(remote.HealthConnected)
	got := remoteProjectMachines([]remote.RemoteStatus{
		{LocalID: 1, RemoteID: "box", DisplayName: "Build box", Hostname: "box.lan", Enabled: true, Health: connected},
		// A refused duplicate must not hand out the accepted machine's ID.
		{LocalID: 2, RemoteID: "box", Hostname: "clone", Enabled: true, Health: string(remote.HealthDuplicateID)},
		{LocalID: 3, RemoteID: "pi", Hostname: "pi", Enabled: true, Health: connected},
		{LocalID: 4, Address: "secret:8230", Enabled: true},
		{LocalID: 5, RemoteID: "off", DisplayName: "secret:8231", Address: "grpcs://secret:8231", Hostname: "attic", Health: connected},
		{LocalID: 6, RemoteID: "old", Hostname: "swapped", Enabled: true, Health: connected},
		{LocalID: 7, RemoteID: "locked", Hostname: "locked", Enabled: true, Health: string(remote.HealthAuthFailed)},
		// The machine this one duplicated was removed since.
		{LocalID: 8, RemoteID: "gone", Hostname: "leftover", Enabled: true, Health: string(remote.HealthDuplicateID)},
		{LocalID: 9, RemoteID: "sick", Hostname: "sick", Enabled: true, Health: string(remote.HealthOffline)},
	}, published, func(id string) bool { return id == "box" })
	want := []projectsmod.Machine{
		{Name: "Build box", RemoteID: "box", Connected: true, Status: "connected", ProjectsLoaded: true},
		{Name: "clone", Status: "duplicate-identity"},
		{Name: "pi", RemoteID: "pi", Status: "offline"},
		{Name: "Remote 4", Status: "offline"},
		{Name: "attic", RemoteID: "off", Status: "disabled"},
		{Name: "swapped", RemoteID: "old", Status: "offline"},
		{Name: "locked", RemoteID: "locked", Status: "auth-failed"},
		{Name: "leftover", Status: "duplicate-identity"},
		{Name: "sick", RemoteID: "sick", Status: "offline"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("machines =\n%+v\nwant\n%+v", got, want)
	}
}

func TestMachinePlatformsUseRoutingIDs(t *testing.T) {
	s := New(nil, statetest.Open(t, ModuleSchemas()...), "127.0.0.1:0", platforms.NewRegistry(), nil)
	// Every adapter is Available, as it is with only retained history.
	for id, p := range map[platforms.ID]platforms.Platform{
		"cnx_work":      &platformtest.Fake{PlatformID: "claudecode"},
		"cnx_signedout": &platformtest.Fake{PlatformID: "claudecode"},
		"cnx_disabled":  &platformtest.Fake{PlatformID: "claudecode"},
		"cnx_removed":   &platformtest.Fake{PlatformID: "claudecode"},
		"r-box:cnx_far": &createNamedRemote{Fake: &platformtest.Fake{PlatformID: "r-box:cnx_far"}, kind: "codex"},
	} {
		if err := s.registry.RegisterConnection(id, p); err != nil {
			t.Fatal(err)
		}
	}
	host := &createConnectionOwner{inventory: hostsvc.ConnectionInventory{Supported: true, Connections: []hostsvc.ConnectionView{
		{ID: "cnx_work", Name: "Work", Kind: "claudecode", Enabled: true, Status: "ready"},
		{ID: "cnx_signedout", Name: "Signed out", Kind: "claudecode", Enabled: true, Status: "sign-in-required"},
		{ID: "cnx_disabled", Name: "Disabled", Kind: "claudecode", Status: "ready"},
	}}}
	s.hostRouter = hostsvc.NewRouter(host)
	local, err := s.machinePlatforms(t.Context(), "local")
	slices.SortFunc(local, func(a, b projectsmod.MachinePlatform) int { return strings.Compare(a.ID, b.ID) })
	if want := []projectsmod.MachinePlatform{
		{ID: "cnx_signedout", Name: "Signed out", Kind: "claudecode"},
		{ID: "cnx_work", Name: "Work", Kind: "claudecode", Available: true},
	}; err != nil || !slices.Equal(local, want) {
		t.Fatalf("local = %+v, %v", local, err)
	}
	box, err := s.machinePlatforms(t.Context(), "box")
	if err != nil || len(box) != 1 || box[0].ID != "r-box:cnx_far" || box[0].Kind != "codex" || !box[0].Available {
		t.Fatalf("remote = %+v, %v", box, err)
	}
	host.inventoryErr = errors.New("unreadable")
	if _, err := s.machinePlatforms(t.Context(), "local"); err == nil {
		t.Fatal("unreadable accounts must not look like an empty list")
	}
	s.registry = nil
	if got, err := s.machinePlatforms(t.Context(), "local"); got != nil || err != nil {
		t.Fatalf("no registry = %v, %v", got, err)
	}
}

type stoppedRuntime struct{ *platformtest.Fake }

func (stoppedRuntime) RuntimeAvailable() bool { return false }

func TestMachinePlatformsWithoutNamedAccounts(t *testing.T) {
	s := New(nil, statetest.Open(t, ModuleSchemas()...), "127.0.0.1:0", platforms.NewRegistry(), nil)
	s.registry.Register(&platformtest.Fake{PlatformID: "opencode"})
	s.registry.Register(stoppedRuntime{&platformtest.Fake{PlatformID: "codex"}})
	for name, host := range map[string]hostsvc.Host{"unsupported": &createConnectionOwner{}, "no accounts": machineTestHost{}} {
		s.hostRouter = hostsvc.NewRouter(host)
		got, err := s.machinePlatforms(t.Context(), "local")
		if err != nil || len(got) != 2 || got[0].ID != "opencode" || !got[0].Available || got[1].Available {
			t.Errorf("%s = %+v, %v", name, got, err)
		}
	}
}

func callProjectsTool(t *testing.T, handler http.Handler, arguments string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"projects","arguments":`+arguments+`}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var response struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || len(response.Result.Content) != 1 {
		t.Fatalf("%s = %d %s: %v", arguments, rec.Code, rec.Body, err)
	}
	return response.Result.Content[0].Text
}

func TestProjectsToolAcrossMachines(t *testing.T) {
	srv := testServer(t)
	registry := platforms.NewRegistry()
	registry.Register(canonicalFake{&fakePlatform{PlatformID: "opencode"}})
	enableRemoteOwner(t, registry)
	service := remote.NewServer(registry, hostlocal.New(hostlocal.Deps{
		Projects: func(context.Context) ([]db.ProjectStats, error) {
			return []db.ProjectStats{{Directory: "/remote/repo", LastUsed: 1}}, nil
		},
	}), "machine", "test")
	listener, err := remote.NewListener(remote.ListenConfig{Addr: "127.0.0.1:0", Token: "sup3r-token", TrustedOverlay: true}, service)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = listener.Serve() }()
	t.Cleanup(listener.Stop)
	mgr := remote.NewManager(srv.registry, srv.router(), srv.stateDB, "opencode")
	srv.SetRemoteManager(mgr)
	t.Cleanup(mgr.Stop)
	handler := srv.buildMCPHandler()
	if _, err := mgr.Add(t.Context(), "grpc://"+listener.Addr(), "sup3r-token", ""); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !mgr.InventoryLoaded("machine") {
		if time.Now().After(deadline) {
			t.Fatal("remote did not connect")
		}
		time.Sleep(5 * time.Millisecond)
	}
	list := callProjectsTool(t, handler, `{"action":"list","remote_id":"machine","intent":"Find the remote checkout"}`)
	if !strings.Contains(list, `"directory": "/remote/repo"`) || !strings.Contains(list, `"remote_id": "machine"`) {
		t.Fatalf("list = %s", list)
	}
	machines := callProjectsTool(t, handler, `{"action":"machines"}`)
	if !strings.Contains(machines, `"remote_id": "local"`) || !strings.Contains(machines, `"id": "r-machine:opencode"`) {
		t.Fatalf("machines = %s", machines)
	}
	for _, text := range []string{list, machines} {
		if strings.Contains(text, "sup3r-token") || strings.Contains(text, listener.Addr()) {
			t.Fatalf("connection details leaked: %s", text)
		}
	}

	listener.Stop()
	for deadline = time.Now().Add(10 * time.Second); mgr.InventoryLoaded("machine"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("remote did not disconnect")
		}
	}
	if got := callProjectsTool(t, handler, `{"action":"list","remote_id":"machine"}`); !strings.Contains(got, "not connected") {
		t.Fatalf("offline machine must fail closed: %s", got)
	}
	if got := callProjectsTool(t, handler, `{"action":"list"}`); !strings.Contains(got, "unavailable_machines") {
		t.Fatalf("offline machine dropped: %s", got)
	}
}
