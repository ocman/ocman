package projectforge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module/moduletest"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type sessionListForge struct{ forge.Forge }

func (sessionListForge) ListPRs(context.Context, string, forge.ListOptions) ([]forge.PR, forge.RateLimit, error) {
	return []forge.PR{{Number: 42, Title: "Linked"}, {Number: 43, Title: "Unlinked"}}, forge.RateLimit{}, nil
}

func TestPRListIncludesLinkedSessions(t *testing.T) {
	m := NewModule(Deps{
		Owner: func(http.ResponseWriter, string, string) (hostsvc.Host, bool) {
			return &fakeHost{upstreams: githubUpstreams("/repo")}, true
		},
		ResolveForge: func(forge.Remote) (forge.Forge, bool) { return sessionListForge{}, true },
	})
	var lookupErr error
	m.PRSessions = func(_ context.Context, owner, host, repo string, numbers []int) (map[int][]SessionRef, error) {
		if !slices.Equal(numbers, []int{42, 43}) {
			t.Fatalf("asked for PRs %v, want those on the page", numbers)
		}
		if owner != "box" || host != "github.com" || repo != "alice/myproj" {
			t.Fatalf("wrong scope: %s %s %s", owner, host, repo)
		}
		return map[int][]SessionRef{42: {{Platform: "r-box:opencode", SessionID: "s1"}, {Platform: "r-box:claude", SessionID: "s2"}}}, lookupErr
	}
	get := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		moduletest.Mount(m).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/project/prs?dir=/repo&remoteId=box&remote=origin", nil))
		return w
	}
	w := get()
	var result struct {
		PRs []struct {
			Number   int
			Sessions []SessionRef
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || len(result.PRs) != 2 {
		t.Fatalf("response=%d %s err=%v", w.Code, w.Body, err)
	}
	if len(result.PRs[0].Sessions) != 2 || result.PRs[0].Sessions[0].Platform != "r-box:opencode" || len(result.PRs[1].Sessions) != 0 {
		t.Fatalf("PRs=%+v", result.PRs)
	}
	lookupErr = errors.New("owner offline")
	if w = get(); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("lookup failure=%d %s", w.Code, w.Body)
	}
}

func TestRemoteSidebarUsesInventoryAndCachedSessionLinks(t *testing.T) {
	m := NewModule(Deps{
		Owner: func(http.ResponseWriter, string, string) (hostsvc.Host, bool) {
			t.Fatal("sidebar tried to resolve the live owner")
			return nil, false
		},
		SidebarUpstreams: func(owner, dir string) ([]forge.Remote, bool) {
			return githubUpstreams(dir).Remotes, owner == "box" && dir == "/repo"
		},
		ResolveForge: func(forge.Remote) (forge.Forge, bool) { return sessionListForge{}, true },
		SidebarPRSessions: func(context.Context, string, string, string, []int) (map[int][]SessionRef, error) {
			return map[int][]SessionRef{42: {{Platform: "r-box:opencode", SessionID: "s1"}}}, nil
		},
	})
	for _, tc := range []struct {
		query string
		code  int
		body  string
	}{
		{"upstreams?dir=/repo&remoteId=box", 200, `"repo":"alice/myproj"`},
		{"prs?dir=/repo&remoteId=box&remote=origin", 200, `"sessionId":"s1"`},
		{"prs?dir=/other&remoteId=box&remote=origin", 503, "metadata unavailable"},
	} {
		w := httptest.NewRecorder()
		moduletest.Mount(m).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/project/"+tc.query+"&sidebar=1", nil))
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.body) {
			t.Errorf("%s = %d %s", tc.query, w.Code, w.Body)
		}
	}
}

func TestTitledSessionsNamesOnlySharedLocalSessions(t *testing.T) {
	m := NewModule(Deps{SessionTitle: func(_ context.Context, platform, id string) string { return platform + " " + id }})
	for _, tc := range []struct {
		name string
		refs []SessionRef
		want []string
	}{
		{"none", nil, nil},
		{"single", []SessionRef{{Platform: "claude", SessionID: "a"}}, []string{""}},
		{"shared", []SessionRef{{Platform: "claude", SessionID: "a"}, {Platform: "opencode", SessionID: "b"}}, []string{"claude a", "opencode b"}},
		{"remote", []SessionRef{{Platform: "r-box:claude", SessionID: "a", Title: "Synced"}, {Platform: "r-box:claude", SessionID: "b"}}, []string{"Synced", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := m.titledSessions(t.Context(), tc.refs)
			if len(got) != len(tc.want) {
				t.Fatalf("sessions=%+v", got)
			}
			for i, ref := range got {
				if ref.Title != tc.want[i] {
					t.Errorf("title %d = %q, want %q", i, ref.Title, tc.want[i])
				}
			}
		})
	}
}

// A browser that leaves the page is not a failure. Any other error still is,
// with its cause in the log.
func TestPRListCancellationIsNotAFailure(t *testing.T) {
	hook := logtest.NewGlobal()
	t.Cleanup(hook.Reset)
	unreadable := errors.New("links unreadable")
	for _, tc := range []struct {
		name     string
		leave    bool
		err      error
		code     int
		warnings int
	}{
		{"request canceled", true, context.Canceled, 499, 0},
		{"canceled query reports its own error", true, errors.New("interrupted (9)"), 499, 0},
		{"canceled owner call", false, status.Error(codes.Canceled, "canceled"), 499, 0},
		{"too slow", false, context.DeadlineExceeded, http.StatusServiceUnavailable, 1},
		{"failure", false, unreadable, http.StatusServiceUnavailable, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hook.Reset()
			ctx, leave := context.WithCancel(t.Context())
			defer leave()
			m := NewModule(Deps{
				Owner: func(http.ResponseWriter, string, string) (hostsvc.Host, bool) {
					return &fakeHost{upstreams: githubUpstreams("/repo")}, true
				},
				ResolveForge: func(forge.Remote) (forge.Forge, bool) { return sessionListForge{}, true },
				PRSessions: func(context.Context, string, string, string, []int) (map[int][]SessionRef, error) {
					if tc.leave {
						leave()
					}
					return nil, tc.err
				},
			})
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/project/prs?dir=/repo&remoteId=box&remote=origin", nil)
			moduletest.Mount(m).ServeHTTP(httpx.WithRequestLog(ctx, w), r)
			var warnings []*log.Entry
			for _, entry := range hook.AllEntries() {
				if entry.Level <= log.WarnLevel {
					warnings = append(warnings, entry)
				}
			}
			if w.Code != tc.code || len(warnings) != tc.warnings {
				t.Fatalf("answered %d %q with %d warnings, want %d with %d", w.Code, w.Body, len(warnings), tc.code, tc.warnings)
			}
			for _, entry := range warnings {
				cause, _ := entry.Data[log.ErrorKey].(error)
				if !errors.Is(cause, tc.err) || entry.Data["remote_id"] != "box" || entry.Data["forge_host"] != "github.com" || entry.Data["repo"] != "alice/myproj" {
					t.Errorf("warning lost its cause or scope: %v", entry.Data)
				}
			}
		})
	}
}
