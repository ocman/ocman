package prworkflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/github"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

func TestSidebarPRRevalidationRejectsCachedHeads(t *testing.T) {
	for _, remote := range []bool{false, true} {
		t.Run(fmt.Sprintf("remote=%t", remote), func(t *testing.T) {
			x := ownerFixture(t)
			x.link(t)
			x.watch(t)
			saved := ownerLink(t, x)
			var upstream atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/repos/team/repo/pulls/42" {
					t.Errorf("unexpected forge request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				switch upstream.Load() {
				case 0:
					fmt.Fprint(w, `{"number":42,"state":"open","head":{"sha":"abc"}}`)
				case 1:
					fmt.Fprint(w, `{"number":42,"state":"open","head":{"sha":"def"}}`)
				default:
					w.Header().Set("Retry-After", "60")
					w.WriteHeader(http.StatusTooManyRequests)
				}
			}))
			defer server.Close()
			client := github.NewWithCredentials(server.URL, t.Name(), server.Client())
			x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return client, true }
			path := "pull-requests?sidebar=1&limit=1"
			if remote {
				path += "&platform=r-box:opencode"
				x.m.d.SidebarLinks = func(string) ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus) {
					return []platforms.PullRequestSidebarLink{{SessionID: saved.SessionID, Remote: saved.Remote, Number: saved.Number, PR: saved.PR, Watching: true}}, platforms.PRSidebarReady
				}
			}
			assertHead := func(path, sha string, unavailable bool) {
				t.Helper()
				w := x.request(t, path, "", http.StatusOK)
				var result struct{ PullRequests []Link }
				if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.PullRequests) != 1 ||
					result.PullRequests[0].PR.HeadSHA != sha || result.PullRequests[0].MetadataUnavailable != unavailable {
					t.Fatalf("expected head %s, unavailable=%t, got %s (%v)", sha, unavailable, w.Body, err)
				}
			}
			assertHead(path, "abc", false)
			upstream.Store(1)
			assertHead(path, "abc", false)
			assertHead(path+"&revalidate=true", "def", false)
			upstream.Store(2)
			assertHead(path+"&revalidate=true", "abc", true)
			if stored := ownerLink(t, x); stored.PR.HeadSHA != saved.PR.HeadSHA || !stored.Watching {
				t.Fatalf("revalidation mutated the saved watch: %+v", stored)
			}
		})
	}
}

func TestSidebarMetadataLimitAndWatchError(t *testing.T) {
	for _, owner := range []string{"local", "remote"} {
		t.Run(owner, func(t *testing.T) {
			x := ownerFixture(t)
			x.link(t)
			l := ownerLink(t, x)
			l.LastError = "saved watch error"
			extra := l
			extra.Number++
			for _, link := range []Link{l, extra} {
				if err := x.m.put(t.Context(), link); err != nil {
					t.Fatal(err)
				}
			}
			path := "pull-requests?sidebar=1&limit=1"
			if owner == "remote" {
				path += "&platform=r-box:opencode"
				x.m.d.SidebarLinks = func(string) ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus) {
					return []platforms.PullRequestSidebarLink{
						{SessionID: l.SessionID, Remote: l.Remote, Number: l.Number, PR: l.PR, LastError: l.LastError},
						{SessionID: extra.SessionID, Remote: extra.Remote, Number: extra.Number, PR: extra.PR},
					}, platforms.PRSidebarReady
				}
			}
			read := func(wantUnavailable bool, wantTitle string) {
				t.Helper()
				w := x.request(t, path, "", http.StatusOK)
				var result struct {
					PullRequests []struct {
						Link
						MetadataUnavailable bool `json:"metadataUnavailable"`
					}
				}
				if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.PullRequests) != 1 {
					t.Fatalf("expected exactly one link: %s (%v)", w.Body, err)
				}
				got := result.PullRequests[0]
				if got.Number != l.Number || got.LastError != l.LastError || got.PR.Title != wantTitle || got.MetadataUnavailable != wantUnavailable {
					t.Fatalf("unexpected metadata response: %+v", got)
				}
			}
			clock := time.Now()
			x.m.d.Now = func() time.Time { return clock }
			x.f.pr.Title = "Live title"
			before := x.f.reads
			read(false, "Live title")
			if x.f.reads != before+1 {
				t.Fatalf("expected one forge read, got %d", x.f.reads-before)
			}
			clock = clock.Add(2 * sidebarMetadataTTL)
			x.f.err = errors.New("forge timed out")
			read(true, l.PR.Title)
			x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return nil, false }
			read(true, l.PR.Title)
		})
	}
}

func TestSavedSidebarLinksDoNotReadForgeMetadata(t *testing.T) {
	for _, remote := range []bool{false, true} {
		name := "local"
		if remote {
			name = "remote"
		}
		t.Run(name, func(t *testing.T) {
			x := ownerFixture(t)
			x.link(t)
			l := ownerLink(t, x)
			x.m.d.Target = func(http.ResponseWriter, *http.Request, string) (Target, bool) {
				t.Fatal("saved sidebar links opened the session")
				return Target{}, false
			}
			path := "pull-requests?sidebar=1&snapshot=true"
			l.Platform = "opencode"
			if remote {
				x.m.d.SidebarLinks = func(string) ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus) {
					return []platforms.PullRequestSidebarLink{{SessionID: l.SessionID, Remote: l.Remote, Number: l.Number, PR: l.PR}}, platforms.PRSidebarReady
				}
				path += "&platform=r-box:opencode"
			} else {
				path += "&platform=" + l.Platform
			}
			before := x.f.reads
			w := x.request(t, path, "", http.StatusOK)
			var result struct{ PullRequests []Link }
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.PullRequests) != 1 || result.PullRequests[0].PR.Title != l.PR.Title {
				t.Fatalf("expected the saved PR: %s (%v)", w.Body, err)
			}
			if x.f.reads != before {
				t.Fatal("saved sidebar links waited for a forge lookup")
			}
		})
	}
}

func TestBackgroundReadMatchesSidebarCounts(t *testing.T) {
	for _, tc := range []struct {
		name, status, pending string
		watching              bool
		want                  int
	}{
		{"linked", "open", "", false, 0},
		{"watching", "open", "", true, 1},
		{"queued update after watch stopped", "open", "private notice", false, 1},
		{"watch and queued update count once", "open", "private notice", true, 1},
		{"merged notice", "merged", "private notice", false, 0},
		{"closed notice", "closed", "private notice", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newFixture(t)
			x.link(t)
			l := x.only(t)
			l.Watching, l.PR.Status, l.Pending = tc.watching, tc.status, tc.pending
			if err := x.m.put(t.Context(), l); err != nil {
				t.Fatal(err)
			}
			w := x.request(t, "pull-requests?background=true", "", 200)
			if strings.Contains(w.Body.String(), "private notice") {
				t.Fatal("background read leaked queued prompt content")
			}
			var response struct {
				PullRequests []struct {
					BackgroundTask bool `json:"backgroundTask"`
				} `json:"pullRequests"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, link := range response.PullRequests {
				if link.BackgroundTask {
					count++
				}
			}
			counts, err := x.m.BackgroundCounts(t.Context())
			if err != nil || count != tc.want || count != counts[state.Key{Platform: l.Platform, SessionID: l.SessionID}] {
				t.Fatalf("composer=%d sidebar=%v want=%d err=%v", count, counts, tc.want, err)
			}
		})
	}
}

func TestBackgroundReadUsesSessionOwnerAndFailsClosed(t *testing.T) {
	hub, owner, bridge := bridgeFixtures(t)
	hub.link(t)
	hub.watch(t)
	before := owner.f.reads
	w := hub.request(t, "pull-requests?background=true", "", 200)
	var response struct {
		PullRequests []Link `json:"pullRequests"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || len(response.PullRequests) != 1 {
		t.Fatalf("response=%s err=%v", w.Body, err)
	}
	l := response.PullRequests[0]
	if !l.BackgroundTask || l.Platform != "r-box:opencode" || owner.f.reads != before || hub.f.reads != 0 {
		t.Fatalf("wrong owner or forge read: %+v owner reads=%d hub reads=%d", l, owner.f.reads, hub.f.reads)
	}
	bridge.err = platforms.ErrRemoteOffline
	hub.request(t, "pull-requests?background=true", "", 503)
}

func TestBackgroundReadStorageFailure(t *testing.T) {
	x := newFixture(t)
	if err := x.m.d.DB.Close(); err != nil {
		t.Fatal(err)
	}
	x.request(t, "pull-requests?background=true", "", 500)
}
