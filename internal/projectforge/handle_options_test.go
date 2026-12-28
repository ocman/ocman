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
	"github.com/ocman/ocman/internal/platforms"
)

type optionsForge struct {
	forge.Forge
	err error
}

func (f optionsForge) LookupPR(context.Context, string, int) (forge.PR, error) {
	return forge.PR{Number: 42, Title: "Fix it", Branch: "feat/x", Status: "open"}, f.err
}

type optionsSessions struct {
	created platforms.CreateSessionRequest
	sent    platforms.SendMessageRequest
}

func (s *optionsSessions) Create(_ context.Context, _ string, req platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
	s.created = req
	return &platforms.CreateSessionResponse{ID: "child"}, nil
}

func (s *optionsSessions) SendMessage(_ context.Context, _ string, req platforms.SendMessageRequest) error {
	s.sent = req
	return nil
}

// The Pull requests page knows a PR's repository but not the name of its git
// remote, and lets the user choose the model and add instructions.
func TestLaunchByRepositoryWithOptions(t *testing.T) {
	const repository = `"repository":{"host":"github.com","repo":"Alice/MyProj"}`
	const options = repository + `,"model":"claudecode:anthropic/opus","reasoning":"high","intent":" Keep the API. "`
	for _, tc := range []struct {
		name, body string
		checkout   bool
		forgeErr   error
		wantCode   int
		wantModel  string
		wantEnd    string
	}{
		{name: "new worktree", body: options, wantCode: 200, wantModel: "claudecode:anthropic/opus", wantEnd: "from the user:\n\nKeep the API."},
		{name: "existing checkout", body: options, checkout: true, wantCode: 200, wantModel: "claudecode:anthropic/opus", wantEnd: "from the user:\n\nKeep the API."},
		{name: "unreadable PR in the prompt", body: options, checkout: true, forgeErr: errors.New("down"), wantCode: 502},
		{name: "defaults", body: repository, wantCode: 200, wantEnd: "without my\nauthorization."},
		{name: "other repository", body: `"repository":{"host":"github.com","repo":"alice/other"}`, wantCode: 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &issueHost{upstreams: githubUpstreams("/repo")}
			if tc.checkout {
				host.worktrees = []git.Worktree{{Path: "/wt/x", Branch: "feat/x"}}
			}
			sessions := &optionsSessions{}
			var model, linkedRemote string
			m := NewModule(Deps{
				Owner:        func(http.ResponseWriter, string, string) (hostsvc.Host, bool) { return host, true },
				ResolveForge: func(forge.Remote) (forge.Forge, bool) { return optionsForge{err: tc.forgeErr}, true },
				CreatePlatform: func(_ context.Context, _ hostsvc.Host, _, ref string) (string, string, error) {
					model = ref
					return "opencode", "opencode", nil
				},
				Registered: func(string) bool { return true },
				Sessions:   sessions,
				LinkPR: func(_ context.Context, _, _, _, _, remote string, _ int, _ *forge.PR) {
					linkedRemote = remote
				},
			})
			w := httptest.NewRecorder()
			body := `{"dir":"/repo","remoteId":"box","type":"pr","number":42,"mode":"worktree","action":"checks",` + tc.body + `}`
			moduletest.Mount(m).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/project/handle", strings.NewReader(body)))
			if w.Code != tc.wantCode {
				t.Fatalf("launch = %d %s", w.Code, w.Body)
			}
			if tc.wantCode != http.StatusOK {
				if tc.wantCode == 409 && !strings.Contains(w.Body.String(), `"code":"repository_not_found"`) {
					t.Fatalf("response = %s", w.Body)
				}
				if sessions.sent.SessionID != "" || linkedRemote != "" {
					t.Fatalf("refused launch still started: %+v", sessions.sent)
				}
				return
			}
			if linkedRemote != "origin" || model != tc.wantModel || sessions.sent.Model != tc.wantModel || !strings.HasSuffix(sessions.sent.Message, tc.wantEnd) {
				t.Fatalf("remote %q, platform model %q, sent %+v", linkedRemote, model, sessions.sent)
			}
			creation := host.got.Creation
			if tc.checkout {
				creation = sessions.created.Creation
			}
			if tc.wantModel == "" {
				if creation != nil {
					t.Fatalf("creation without a choice = %+v", creation)
				}
				return
			}
			if creation == nil || creation.Model != tc.wantModel || creation.Reasoning != "high" || sessions.sent.Reasoning != "high" {
				t.Fatalf("creation = %+v, sent %+v", creation, sessions.sent)
			}
		})
	}
}
