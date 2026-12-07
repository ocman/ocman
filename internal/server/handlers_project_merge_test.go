package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
)

func TestProjectMergeSurvivesUpstreamChanges(t *testing.T) {
	for _, changed := range []string{"source", "target", "both"} {
		t.Run(changed, func(t *testing.T) {
			srv := testServer(t)
			source := db.ProjectStats{Directory: "/source", SessionCount: 2}
			target := db.ProjectStats{Directory: "/target", SessionCount: 1}
			srv.remoteProjectsFn = func() []db.ProjectStats { return []db.ProjectStats{source, target} }
			rr := httptest.NewRecorder()
			serveModule(srv, srv.projectsModule(), rr, httptest.NewRequest(http.MethodPost, "/api/project/merge", strings.NewReader(`{"source":{"directory":"/source"},"target":{"directory":"/target"}}`)))
			if rr.Code != http.StatusOK {
				t.Fatalf("merge: %d %s", rr.Code, rr.Body.String())
			}
			if changed != "target" {
				source.UpstreamKeys = []string{"new-source"}
			}
			if changed != "source" {
				target.UpstreamKeys = []string{"new-target"}
			}
			projects := projectCheckouts(t, srv)
			if projects[0].ProjectKey != projects[1].ProjectKey {
				t.Fatalf("upstream change undid merge: %+v", projects)
			}
		})
	}
}

func TestProjectMergeSurvivesMissingTargetAndMergesAgain(t *testing.T) {
	srv := testServer(t)
	projects := []db.ProjectStats{{Directory: "/source"}, {Directory: "/target", RemoteID: "box"}, {Directory: "/next"}}
	srv.remoteProjectsFn = func() []db.ProjectStats { return append([]db.ProjectStats(nil), projects...) }
	merge := func(body string) {
		t.Helper()
		rr := httptest.NewRecorder()
		serveModule(srv, srv.projectsModule(), rr, httptest.NewRequest(http.MethodPost, "/api/project/merge", strings.NewReader(body)))
		if rr.Code != http.StatusOK {
			t.Fatalf("merge: %d %s", rr.Code, rr.Body.String())
		}
	}
	merge(`{"source":{"directory":"/source"},"target":{"directory":"/target","remoteId":"box"}}`)
	projects = []db.ProjectStats{projects[0], projects[2]}
	got := projectCheckouts(t, srv)
	if got[0].ProjectKey != "dir:box:/target" || got[0].MergedIntoDirectory != "/target" {
		t.Fatalf("missing target erased merge: %+v", got)
	}
	merge(`{"source":{"directory":"/target","remoteId":"box"},"target":{"directory":"/next"}}`)
	got = projectCheckouts(t, srv)
	if got[0].ProjectKey != got[1].ProjectKey || got[0].MergedIntoDirectory != "/next" {
		t.Fatalf("chained merge lost source: %+v", got)
	}
}

func TestProjectMergeCombinesCrossedUpstreamGroups(t *testing.T) {
	srv := testServer(t)
	projects := []db.ProjectStats{{Directory: "/a"}, {Directory: "/b"}, {Directory: "/c"}, {Directory: "/d"}}
	srv.remoteProjectsFn = func() []db.ProjectStats { return append([]db.ProjectStats(nil), projects...) }
	for _, body := range []string{
		`{"source":{"directory":"/a"},"target":{"directory":"/b"}}`,
		`{"source":{"directory":"/c"},"target":{"directory":"/d"}}`,
	} {
		rr := httptest.NewRecorder()
		serveModule(srv, srv.projectsModule(), rr, httptest.NewRequest(http.MethodPost, "/api/project/merge", strings.NewReader(body)))
		if rr.Code != http.StatusOK {
			t.Fatalf("merge: %d %s", rr.Code, rr.Body.String())
		}
	}
	projects[0].UpstreamKeys, projects[3].UpstreamKeys = []string{"x"}, []string{"x"}
	projects[1].UpstreamKeys, projects[2].UpstreamKeys = []string{"y"}, []string{"y"}
	for range 2 {
		got := projectCheckouts(t, srv)
		for _, p := range got {
			if p.ProjectKey != got[0].ProjectKey || p.MergedIntoDirectory != "/b" {
				t.Fatalf("crossed upstreams split saved merges: %+v", got)
			}
		}
		for i, j := 0, len(projects)-1; i < j; i, j = i+1, j-1 {
			projects[i], projects[j] = projects[j], projects[i]
		}
	}
}

func projectCheckouts(t *testing.T, srv *Server) []db.ProjectStats {
	t.Helper()
	projects, err := srv.listProjects(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return projects
}
