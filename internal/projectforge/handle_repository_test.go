package projectforge

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/module/moduletest"
)

// checkoutsHost has several repositories; any other directory is not one.
type checkoutsHost struct {
	issueHost
	repos map[string]string
}

func (h *checkoutsHost) ProjectUpstreams(_ context.Context, dir string) (*hostsvc.ProjectUpstreams, error) {
	repo, ok := h.repos[dir]
	if !ok {
		return nil, git.ErrNotARepo
	}
	if repo == "broken" {
		return nil, errors.New("git failed")
	}
	return &hostsvc.ProjectUpstreams{RepoRoot: dir, Remotes: []forge.Remote{{Name: "origin", Host: "github.com", Repo: repo}}}, nil
}

// A session can open a PR in another repository than its own project.
func TestLaunchFindsProjectOfLinkedRepository(t *testing.T) {
	for _, tc := range []struct {
		name, dir, target string
		candidates        []string
		listErr           error
		wantCode          int
		wantDir           string
	}{
		{name: "other project", dir: "/gateway", candidates: []string{"/gone", "/moved", "/suite"}, wantCode: 200, wantDir: "/suite"},
		{name: "session outside a repository", dir: "/home", candidates: []string{"/suite"}, wantCode: 200, wantDir: "/suite"},
		{name: "own project wins", dir: "/suite2", candidates: []string{"/suite"}, wantCode: 200, wantDir: "/suite2"},
		{name: "a failing checkout does not hide the next", dir: "/gateway", candidates: []string{"/broken", "/suite"}, wantCode: 200, wantDir: "/suite"},
		{name: "none", dir: "/gateway", candidates: []string{"/moved"}, wantCode: 409},
		{name: "only a failing checkout", dir: "/gateway", candidates: []string{"/broken"}, wantCode: 502},
		{name: "project list unavailable", dir: "/gateway", listErr: errors.New("down"), wantCode: 502},
		{name: "named remote outside a repository", dir: "/home", target: `"remote":"origin"`, candidates: []string{"/suite"}, wantCode: 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &checkoutsHost{repos: map[string]string{"/gateway": "acme/gateway", "/moved": "acme/moved", "/suite": "acme/suite", "/suite2": "acme/suite", "/broken": "broken"}}
			sessions := &optionsSessions{}
			m := NewModule(Deps{
				Owner:        func(http.ResponseWriter, string, string) (hostsvc.Host, bool) { return host, true },
				ResolveForge: func(forge.Remote) (forge.Forge, bool) { return optionsForge{}, true },
				RepositoryProjects: func(_ context.Context, remoteID, host, repo string) ([]string, error) {
					if remoteID != "box" || host != "github.com" || repo != "acme/suite" {
						t.Errorf("looked up %s %s/%s", remoteID, host, repo)
					}
					return tc.candidates, tc.listErr
				},
				CreatePlatform: func(context.Context, hostsvc.Host, string, string) (string, string, error) {
					return "opencode", "opencode", nil
				},
				Registered: func(string) bool { return true },
				Sessions:   sessions,
			})
			target := tc.target
			if target == "" {
				target = `"repository":{"host":"github.com","repo":"acme/suite"}`
			}
			body := `{"dir":"` + tc.dir + `","remoteId":"box","type":"pr","number":42,"mode":"session","action":"conflicts",` + target + `}`
			w := httptest.NewRecorder()
			moduletest.Mount(m).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/project/handle", strings.NewReader(body)))
			if w.Code != tc.wantCode || sessions.created.Directory != tc.wantDir {
				t.Fatalf("launch = %d in %q: %s", w.Code, sessions.created.Directory, w.Body)
			}
		})
	}
}
