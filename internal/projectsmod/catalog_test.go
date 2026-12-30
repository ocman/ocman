package projectsmod

import (
	"context"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
)

func TestFinalCatalog(t *testing.T) {
	for _, reversed := range []bool{false, true} {
		checkouts := []db.ProjectStats{
			{Directory: "/remote/copy", AssociatedDirectory: "/remote/repo", RemoteID: "box", ProjectKey: "shared", SessionCount: 2, Archived: true},
			{Directory: "/local/repo", ProjectKey: "shared", SessionCount: 3, Archived: true},
			{Directory: "/elsewhere", ProjectKey: "other", LastUsed: 100},
		}
		if reversed {
			checkouts[0], checkouts[2] = checkouts[2], checkouts[0]
		}
		catalog := finalCatalog(checkouts)
		if len(catalog.projects) != 2 || catalog.projects[0].Directory != "/elsewhere" || catalog.projects[1].Directory != "/local/repo" || catalog.projects[1].SessionCount != 5 || !catalog.projects[1].Archived {
			t.Fatalf("final projects: %+v", catalog.projects)
		}
		if identity := catalog.resolve(projectCheckout{Directory: "/remote/copy", RemoteID: "box"}); identity.Directory != "/local/repo" || identity.RemoteID != "" {
			t.Fatalf("local representative: %+v", identity)
		}
	}
	associated := finalCatalog([]db.ProjectStats{{Directory: "/copy", AssociatedDirectory: "/repo", ProjectKey: "shared"}})
	if associated.projects[0].Directory != "/repo" || associated.resolve(projectCheckout{Directory: "/repo"}).Key != "shared" {
		t.Fatalf("source association lost: %+v", associated)
	}
	if got := finalCatalog(nil).projects; got == nil || len(got) != 0 {
		t.Fatalf("empty API list: %+v", got)
	}
	tied := finalCatalog([]db.ProjectStats{{Directory: "/b", ProjectKey: "b"}, {Directory: "/a", ProjectKey: "a"}})
	if tied.projects[0].Directory != "/a" {
		t.Fatalf("unstable order for equal activity: %+v", tied.projects)
	}
}

func TestRepositoryDirectories(t *testing.T) {
	const suite = "github.com/acme/suite"
	f := newLookupFixture(t,
		[]db.ProjectStats{
			{Directory: "/src/gateway", UpstreamKeys: []string{"github.com/acme/gateway"}, LastUsed: 9},
			{Directory: "/src/archived", UpstreamKeys: []string{suite}, LastUsed: 8},
			{Directory: "/src/older", UpstreamKeys: []string{suite}, LastUsed: 2},
			{Directory: "/src/.worktrees/fork/topic", UpstreamKeys: []string{"github.com/me/suite", suite}, LastUsed: 3},
			{Directory: "/src/forge", UpstreamKeys: []string{"code.example.com:2222/Team/App"}, LastUsed: 1},
		},
		[]db.ProjectStats{{Directory: "/home/suite", UpstreamKeys: []string{suite}, RemoteID: "box", LastUsed: 7}})
	if err := f.store.ArchiveProject(t.Context(), "local", "/src/archived"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ remoteID, host, repo, want string }{
		{"local", "github.com", "Acme/Suite", "/src/fork /src/older /src/archived"},
		{"box", "github.com", "acme/suite", "/home/suite"},
		{"local", "code.example.com", "team/app", "/src/forge"},
		{"local", "code.example.com:22", "team/app", "/src/forge"},
		{"local", "github.com", "acme/absent", ""},
	} {
		got, err := f.m.RepositoryDirectories(t.Context(), tc.remoteID, tc.host, tc.repo)
		if err != nil || strings.Join(got, " ") != tc.want {
			t.Errorf("%s %s/%s = %v, %v; want %s", tc.remoteID, tc.host, tc.repo, got, err, tc.want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.m.RepositoryDirectories(ctx, "local", "github.com", "acme/suite"); err == nil {
		t.Error("a failed project list was reported as no projects")
	}
}
