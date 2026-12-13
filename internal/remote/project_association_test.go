package remote

import (
	"context"
	"testing"

	"github.com/ocman/ocman/internal/db"
)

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
