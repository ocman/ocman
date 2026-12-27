package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	hostlocal "github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/platformconnections"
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
		{LocalID: 5, RemoteID: "off", DisplayName: "secret:8231", Address: "secret:8231", Hostname: "attic", Health: connected},
		{LocalID: 6, RemoteID: "old", Hostname: "swapped", Enabled: true, Health: connected},
		{LocalID: 7, RemoteID: "locked", Hostname: "locked", Enabled: true, Health: string(remote.HealthAuthFailed)},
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
		{Name: "sick", RemoteID: "sick", Status: "offline"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("machines =\n%+v\nwant\n%+v", got, want)
	}
}

func TestMachinePlatformsUseRoutingIDs(t *testing.T) {
	core := statetest.Open(t, ModuleSchemas()...)
	store := platformconnections.New(core)
	if _, err := store.Initialize(t.Context(), platformconnections.Seed{ExistingInstallation: true, Connections: []platformconnections.Input{{Kind: "claudecode", Name: "Personal", Configuration: "existing", Directory: t.TempDir(), Enabled: true}}, DefaultKind: "claudecode"}); err != nil {
		t.Fatal(err)
	}
	create := func(name string, enabled bool) platforms.ID {
		c, err := store.Create(t.Context(), platformconnections.Input{Kind: "claudecode", Name: name, Configuration: "isolated", Directory: t.TempDir(), Enabled: enabled})
		if err != nil {
			t.Fatal(err)
		}
		return platforms.ID(c.ID)
	}
	work, disabled := create("Work", true), create("Disabled", false)
	reg := platforms.NewRegistry()
	unavailable := false
	for id, p := range map[platforms.ID]platforms.Platform{
		work:            &platformtest.Fake{PlatformID: "claudecode", Availability: &unavailable},
		disabled:        &platformtest.Fake{PlatformID: "claudecode"},
		"cnx_removed":   &platformtest.Fake{PlatformID: "claudecode"},
		"r-box:cnx_far": &createNamedRemote{Fake: &platformtest.Fake{PlatformID: "r-box:cnx_far"}, kind: "codex"},
	} {
		if err := reg.RegisterConnection(id, p); err != nil {
			t.Fatal(err)
		}
	}
	s := New(nil, core, "127.0.0.1:0", reg, nil)
	s.connectionStore = store
	local, err := s.machinePlatforms(t.Context(), "local")
	if err != nil || len(local) != 1 || local[0] != (projectsmod.MachinePlatform{ID: string(work), Name: "Work", Kind: "claudecode"}) {
		t.Fatalf("local = %+v, %v", local, err)
	}
	box, err := s.machinePlatforms(t.Context(), "box")
	if err != nil || len(box) != 1 || box[0].ID != "r-box:cnx_far" || box[0].Kind != "codex" || !box[0].Available {
		t.Fatalf("remote = %+v, %v", box, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.machinePlatforms(ctx, "local"); err == nil {
		t.Fatal("unreadable connections must not look like an empty list")
	}
	s.registry = nil
	if got, err := s.machinePlatforms(t.Context(), "local"); got != nil || err != nil {
		t.Fatalf("no registry = %v, %v", got, err)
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
