package projectforge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/github"
	"github.com/ocman/ocman/internal/hostsvc"
)

// GitHub returns PRs among the issues. Dropping them must not make a full page
// look like the last one.
func TestIssuePagingCountsDroppedPullRequests(t *testing.T) {
	for _, tc := range []struct {
		rows int
		want bool
	}{{30, true}, {29, false}} {
		rows := strings.Repeat(`{"number":2,"title":"PR","pull_request":{}},`, tc.rows-1) + `{"number":1,"title":"Issue"}`
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("[" + rows + "]")) }))
		t.Cleanup(api.Close)
		m := NewModule(Deps{
			Owner: func(http.ResponseWriter, string, string) (hostsvc.Host, bool) {
				return &fakeHost{upstreams: githubUpstreams("/repo")}, true
			},
			ResolveForge: func(forge.Remote) (forge.Forge, bool) {
				return github.NewWithCredentials(api.URL, "", api.Client()), true
			},
		})
		w := httptest.NewRecorder()
		m.handleIssues(w, httptest.NewRequest(http.MethodGet, "/api/project/issues?dir=/repo&remoteId=local&remote=origin", nil))
		var out struct {
			Issues     []forge.Issue `json:"issues"`
			Pagination struct{ HasMore bool }
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Issues) != 1 || out.Pagination.HasMore != tc.want {
			t.Errorf("%d rows: %d %s %v", tc.rows, w.Code, w.Body, err)
		}
	}
}
