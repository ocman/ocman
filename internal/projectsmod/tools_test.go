package projectsmod

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcptest"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/testutil"
)

const day = int64(24 * 60 * 60 * 1000)

type lookupFixture struct {
	*fixture
	srv         *mcptest.Server
	machines    []Machine
	machinesErr error
	platforms   map[string][]MachinePlatform
	platformErr error
	asked       []string
}

func newLookupFixture(t *testing.T, local, remote []db.ProjectStats) *lookupFixture {
	t.Helper()
	f := &lookupFixture{fixture: newFixture(t, local...), machines: []Machine{
		{Name: "laptop", RemoteID: "local", Connected: true, Status: MachineConnected, ProjectsLoaded: true},
		{Name: "buildbox", RemoteID: "box", Connected: true, Status: MachineConnected, ProjectsLoaded: true},
	}}
	f.m.d.RemoteProjects = func() []db.ProjectStats { return append([]db.ProjectStats(nil), remote...) }
	f.m.d.Machines = func(context.Context) ([]Machine, error) { return f.machines, f.machinesErr }
	f.m.d.Platforms = func(_ context.Context, id string) ([]MachinePlatform, error) {
		f.asked = append(f.asked, id)
		return f.platforms[id], f.platformErr
	}
	srv, err := mcptest.NewServer(t, f.m.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	f.srv = srv
	return f
}

func (f *lookupFixture) lookup(t *testing.T, args map[string]any) projectListResult {
	t.Helper()
	args["action"] = "list"
	result := testutil.CallTool(t, f.srv, "projects", args)
	var out projectListResult
	if err := json.Unmarshal([]byte(testutil.ResultText(result)), &out); err != nil || result.IsError {
		t.Fatalf("list %v = %s: %v", args, testutil.ResultText(result), err)
	}
	return out
}

func (f *lookupFixture) lookupError(t *testing.T, args map[string]any) string {
	t.Helper()
	result := testutil.CallTool(t, f.srv, "projects", args)
	if !result.IsError {
		t.Fatalf("%v succeeded: %s", args, testutil.ResultText(result))
	}
	return testutil.ResultText(result)
}

func locations(rows []projectLocation) string {
	var out []string
	for _, row := range rows {
		out = append(out, row.RemoteID+":"+row.Directory)
	}
	return strings.Join(out, " ")
}

func TestProjectsToolListsEveryLocation(t *testing.T) {
	f := newLookupFixture(t,
		[]db.ProjectStats{
			{Directory: "/src/web", UpstreamKeys: []string{"forge/team/web"}, LastUsed: 3 * day},
			{Directory: "/src/.worktrees/web/topic", LastUsed: 5 * day},
			{Directory: "/src/notes", LastUsed: day},
			{Directory: "/data/copy", PrivatePlugin: true, LastUsed: 9 * day},
		},
		[]db.ProjectStats{
			{Directory: "/home/web", UpstreamKeys: []string{"forge/team/web"}, RemoteID: "box", RemoteName: "10.0.0.7:8230", LastUsed: 4 * day},
			{Directory: "/data/source", AssociatedDirectory: "/home/web", PrivatePlugin: true, RemoteID: "box", LastUsed: 6 * day},
		})
	got := f.lookup(t, map[string]any{})
	if locations(got.Projects) != "box:/home/web local:/src/web local:/src/notes" || got.Total != 3 || got.UnavailableMachines != nil {
		t.Fatalf("list = %+v", got)
	}
	remote, local := got.Projects[0], got.Projects[1]
	if remote.ProjectID != "git:forge/team/web" || remote.ProjectID != local.ProjectID || remote.Machine != "buildbox" || local.Machine != "laptop" || local.Name != "web" {
		t.Fatalf("rows = %+v %+v", remote, local)
	}
	if remote.LastActivity != "1970-01-07T00:00:00Z" || local.LastActivity != "1970-01-06T00:00:00Z" {
		t.Fatalf("activity = %q %q", remote.LastActivity, local.LastActivity)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"text", map[string]any{"query": " NOTES "}, "local:/src/notes"},
		{"repository", map[string]any{"query": "team/web"}, "box:/home/web local:/src/web"},
		{"machine name", map[string]any{"query": "buildbox"}, "box:/home/web"},
		{"no match", map[string]any{"query": "absent"}, ""},
		{"remote", map[string]any{"remote_id": "box"}, "box:/home/web"},
		{"local", map[string]any{"remote_id": "local", "query": "web"}, "local:/src/web"},
	} {
		if got := f.lookup(t, tc.args); locations(got.Projects) != tc.want {
			t.Errorf("%s = %s, want %s", tc.name, locations(got.Projects), tc.want)
		}
	}
	if got := f.lookup(t, map[string]any{"limit": 1}); len(got.Projects) != 1 || got.Total != 3 {
		t.Fatalf("limited = %+v", got)
	}
}

func TestProjectsToolArchivedProjects(t *testing.T) {
	f := newLookupFixture(t, []db.ProjectStats{{Directory: "/old", LastUsed: 2}, {Directory: "/same", LastUsed: 2}, {Directory: "/new", LastUsed: 2}}, []db.ProjectStats{{Directory: "/same", RemoteID: "box"}})
	for _, dir := range []string{"/old", "/same"} {
		if err := f.store.ArchiveProject(t.Context(), "local", dir); err != nil {
			t.Fatal(err)
		}
	}
	// The same path on another machine is a different project.
	if got := f.lookup(t, map[string]any{}); locations(got.Projects) != "local:/new box:/same" || got.Projects[1].LastActivity != "" {
		t.Fatalf("default = %+v", got.Projects)
	}
	got := f.lookup(t, map[string]any{"include_archived": true})
	if locations(got.Projects) != "local:/new local:/old local:/same box:/same" || got.Projects[0].Archived || !got.Projects[1].Archived || got.Projects[3].Archived {
		t.Fatalf("with archived = %+v", got.Projects)
	}
}

func TestProjectsToolNeverClearsArchiveMarkers(t *testing.T) {
	future := time.Now().Add(time.Hour).UnixMilli()
	f := newLookupFixture(t, []db.ProjectStats{{Directory: "/revived", LastUsed: future}}, nil)
	if err := f.store.ArchiveProject(t.Context(), "local", "/revived"); err != nil {
		t.Fatal(err)
	}
	markers := func() int {
		archived, err := f.store.ArchivedProjects(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return len(archived)
	}
	if got := f.lookup(t, map[string]any{}); locations(got.Projects) != "local:/revived" || got.Projects[0].Archived {
		t.Fatalf("newer activity must win: %+v", got.Projects)
	}
	if markers() != 1 {
		t.Fatal("a read-only lookup deleted the archive marker")
	}
	if got := f.list(t); got[0].Archived || markers() != 0 {
		t.Fatalf("the dashboard list must still clear it: %+v", got)
	}
}

func TestProjectLocationsArchiveWholeProjects(t *testing.T) {
	rows := projectLocations([]db.ProjectStats{{Directory: "/a", ProjectKey: "k", Archived: true}, {Directory: "/b", RemoteID: "box", ProjectKey: "k"}}, nil)
	if len(rows) != 2 || rows[0].Archived || rows[1].Archived {
		t.Fatalf("a project with an active checkout is not archived: %+v", rows)
	}
}

func TestProjectsToolReportsUnavailableMachines(t *testing.T) {
	f := newLookupFixture(t, []db.ProjectStats{{Directory: "/src/web", LastUsed: 2}}, []db.ProjectStats{{Directory: "/cached", RemoteID: "pi", LastUsed: 1}})
	f.machines = append(f.machines[:1],
		Machine{Name: "pi", RemoteID: "pi", Status: MachineOffline},
		Machine{Name: "clone", Status: "duplicate-identity"},
		Machine{Name: "fresh", RemoteID: "fresh", Connected: true, Status: MachineConnected},
	)
	got := f.lookup(t, map[string]any{})
	if want := []unavailableMachine{{"pi", "pi", MachineOffline}, {"clone", "", "duplicate-identity"}, {"fresh", "fresh", machineProjectsPending}}; len(got.UnavailableMachines) != 3 || got.UnavailableMachines[0] != want[0] || got.UnavailableMachines[1] != want[1] || got.UnavailableMachines[2] != want[2] {
		t.Fatalf("unavailable = %+v", got.UnavailableMachines)
	}
	if locations(got.Projects) != "local:/src/web" {
		t.Fatalf("offline machine still contributes cached rows: %+v", got.Projects)
	}
	if got := f.lookup(t, map[string]any{"remote_id": "local"}); got.UnavailableMachines != nil {
		t.Fatalf("local listing blames other machines: %+v", got)
	}
	if got := f.lookup(t, map[string]any{"remote_id": "fresh"}); len(got.Projects) != 0 || len(got.UnavailableMachines) != 1 {
		t.Fatalf("pending machine = %+v", got)
	}
	if got := f.lookupError(t, map[string]any{"action": "list", "remote_id": "pi"}); !strings.Contains(got, "not connected") {
		t.Fatal(got)
	}
	if got := f.lookupError(t, map[string]any{"action": "list", "remote_id": "nope"}); !strings.Contains(got, "unknown remote_id") {
		t.Fatal(got)
	}
}

func TestProjectsToolReportsMachinesThatChangeDuringTheRead(t *testing.T) {
	f := newLookupFixture(t, nil, nil)
	online, offline := f.machines[1], Machine{Name: "buildbox", RemoteID: "box", Status: MachineOffline}
	for name, tc := range map[string]struct {
		reads [2]Machine
		want  string
	}{
		"dropped":   {[2]Machine{online, offline}, MachineOffline},
		"connected": {[2]Machine{offline, online}, machineProjectsPending},
	} {
		calls := 0
		f.m.d.Machines = func(context.Context) ([]Machine, error) {
			calls++
			return []Machine{f.machines[0], tc.reads[(calls-1)%2]}, nil
		}
		if got := f.lookup(t, map[string]any{}); len(got.UnavailableMachines) != 1 || got.UnavailableMachines[0].Status != tc.want {
			t.Errorf("%s = %+v", name, got.UnavailableMachines)
		}
	}
}

func TestProjectsToolMachines(t *testing.T) {
	f := newLookupFixture(t, nil, nil)
	f.machines = append(f.machines, Machine{Name: "pi", RemoteID: "pi", Status: MachineOffline})
	f.platforms = map[string][]MachinePlatform{"box": {{ID: "r-box:claudecode", Name: "Claude Code", Kind: "claudecode", Available: true}}}
	result := testutil.CallTool(t, f.srv, "projects", map[string]any{"action": "machines"})
	var got struct {
		Machines []struct {
			Machine
			Platforms []MachinePlatform `json:"platforms"`
		} `json:"machines"`
	}
	if err := json.Unmarshal([]byte(testutil.ResultText(result)), &got); err != nil || len(got.Machines) != 3 {
		t.Fatalf("machines = %s: %v", testutil.ResultText(result), err)
	}
	if m := got.Machines[1]; !m.Connected || len(m.Platforms) != 1 || m.Platforms[0] != f.platforms["box"][0] {
		t.Fatalf("connected = %+v", m)
	}
	if m := got.Machines[2]; m.Connected || m.Status != MachineOffline || m.RemoteID != "pi" || m.Platforms == nil || len(m.Platforms) != 0 {
		t.Fatalf("offline = %+v", m)
	}
	if strings.Join(f.asked, " ") != "local box" {
		t.Fatalf("platforms read for %v", f.asked)
	}
}

func TestProjectsToolHelpAndErrors(t *testing.T) {
	f := newLookupFixture(t, nil, nil)
	help := testutil.CallTool(t, f.srv, "projects", map[string]any{"action": "help"})
	for _, want := range []string{"include_archived", "platforms[].id", "unavailable_machines"} {
		if help.IsError || !strings.Contains(testutil.ResultText(help), want) {
			t.Fatalf("help misses %s: %s", want, testutil.ResultText(help))
		}
	}
	for want, args := range map[string]map[string]any{
		"action is required":                 {},
		"unknown action":                     {"action": "archive"},
		"query must be a string":             {"action": "list", "query": 1},
		"remote_id must be a string":         {"action": "list", "remote_id": true},
		"include_archived must be a boolean": {"action": "list", "include_archived": "yes"},
		"limit must be":                      {"action": "list", "limit": 0},
		"from 1 to 500":                      {"action": "list", "limit": 501},
		"a whole number":                     {"action": "list", "limit": 1.5},
		"limit must be a whole":              {"action": "list", "limit": "5"},
	} {
		if got := f.lookupError(t, args); !strings.Contains(got, want) {
			t.Errorf("%v = %q, want %q", args, got, want)
		}
	}
	if got := f.lookup(t, map[string]any{}); got.Projects == nil || got.Total != 0 {
		t.Fatalf("empty list = %+v", got)
	}

	f.platformErr = errors.New("secret detail")
	if got := f.lookupError(t, map[string]any{"action": "machines"}); got != "could not load platforms; retry later" {
		t.Fatal(got)
	}
	f.host.err = errors.New("secret detail")
	if got := f.lookupError(t, map[string]any{"action": "list"}); got != "could not load projects; retry later" {
		t.Fatal(got)
	}
	// Unreadable remotes must not look like a single-machine setup.
	f.machinesErr = errors.New("secret detail")
	for _, action := range []string{"list", "machines"} {
		if got := f.lookupError(t, map[string]any{"action": action}); got != "could not load machines; retry later" {
			t.Fatal(got)
		}
	}
}

func TestProjectsToolNeedsItsDependencies(t *testing.T) {
	if tools := newFixture(t).m.Tools(); tools != nil {
		t.Fatalf("tools without machine lookup = %v", tools)
	}
}
