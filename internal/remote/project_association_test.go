package remote

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

type pluginInventoryHost struct{ localStubHost }

func (pluginInventoryHost) Projects(context.Context) ([]db.ProjectStats, error) {
	return []db.ProjectStats{
		{Directory: "/repo"},
		{Directory: "/linked", PrivatePlugin: true, AssociatedDirectory: "/repo"},
		{Directory: "/private", PrivatePlugin: true, SessionCount: 3},
	}, nil
}

func TestProjectsRequiresOptInForPrivateInventory(t *testing.T) {
	conn := connectWorkOwner(t, NewServer(platforms.NewRegistry(), pluginInventoryHost{}, "owner", "test"))
	if _, err := hostCall[[]ProjectIdentity](t.Context(), conn, "Projects", "invalid"); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("malformed inventory options: %v", err)
	}
	legacy, err := hostCall[[]ProjectIdentity](t.Context(), conn, "Projects", nil)
	if err != nil || len(legacy) != 2 || legacy[0].Dir != "/repo" || legacy[1].AssociatedDirectory != "/repo" {
		t.Fatalf("legacy inventory: %+v, %v", legacy, err)
	}
	current, err := (&remoteHost{conn: conn}).Projects(t.Context())
	if err != nil || len(current) != 3 || !current[2].PrivatePlugin || current[2].Directory != "/private" || current[2].SessionCount != 3 {
		t.Fatalf("merge-aware inventory: %+v, %v", current, err)
	}
}

func TestAssociatedSourceSkipsGitDiscoveryAndClearsInheritedRemotes(t *testing.T) {
	previous := projectUpstreamsCache
	defer func() { projectUpstreamsCache = previous }()
	projectUpstreamsCache = newOriginCache()
	target := t.TempDir()
	reads := 0
	projectUpstreamsCache.read = func(_ context.Context, dir string) (string, error) {
		reads++
		if dir != target {
			t.Errorf("private source triggered Git discovery: %s", dir)
		}
		return "origin https://host/project.git (fetch)", nil
	}
	projects := []db.ProjectStats{
		{Directory: "/deleted/source", AssociatedDirectory: target, UpstreamKeys: []string{"unrelated/parent"}, UpstreamOrigin: "unrelated/parent"},
		{Directory: target},
		{Directory: t.TempDir(), PrivatePlugin: true, UpstreamKeys: []string{"unrelated/parent"}},
	}
	if err := EnrichProjectStats(t.Context(), projects); err != nil {
		t.Fatal(err)
	}
	if reads != 1 || len(projects[0].UpstreamKeys) != 0 || projects[0].UpstreamOrigin != "" || len(projects[1].UpstreamKeys) != 1 || len(projects[2].UpstreamKeys) != 0 {
		t.Fatalf("associated discovery: reads=%d projects=%+v", reads, projects)
	}
}

func TestRemoteInventoryPreservesAssociationAndNeverOffersSourceAsTarget(t *testing.T) {
	m := newInvManager(t)
	stats := []db.ProjectStats{
		{Directory: "/private/source", PrivatePlugin: true, AssociatedDirectory: "/remote/project", SessionCount: 2},
		{Directory: "/remote/project", UpstreamKeys: []string{"host/project"}},
	}
	m.inventory["box"] = projectIdentities(stats)
	projects := m.RemoteProjects()
	if len(projects) != 2 || !projects[0].PrivatePlugin || projects[0].AssociatedDirectory != "/remote/project" || projects[0].RemoteID != "box" || projects[0].SessionCount != 2 {
		t.Fatalf("remote inventory lost attribution: %+v", projects)
	}
	AssignProjectKeys(projects)
	if projects[0].ProjectKey != projects[1].ProjectKey {
		t.Fatal("remote source copy was not grouped with remote project")
	}
	local := []ProjectIdentity{
		{Dir: "/private/local-source", AssociatedDirectory: "/local/project", UpstreamKeys: []string{"host/project"}},
		{Dir: "/local/project", UpstreamKeys: []string{"host/project"}},
	}
	targets := m.ResolveProjectTargets(db.ProjectStats{Directory: "/local/project", UpstreamKeys: []string{"host/project"}}, local)
	if len(targets) != 2 {
		t.Fatalf("project targets: %+v", targets)
	}
	for _, target := range targets {
		if target.Dir != "/local/project" && target.Dir != "/remote/project" {
			t.Fatalf("private source copy offered for session creation: %+v", target)
		}
	}
}
