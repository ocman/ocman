package prworkflow

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
)

// heldForge holds every PR lookup until release is closed.
type heldForge struct {
	*mergeForge
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

// free lets every held and later lookup finish.
func (f *heldForge) free() { f.once.Do(func() { close(f.release) }) }

// during runs f in the background until its lookup is held. The returned join
// lets it finish; a test that fails before joining still cleans up.
func (f *heldForge) during(t *testing.T, run func()) (join func()) {
	t.Helper()
	done := make(chan struct{})
	join = func() { f.free(); <-done }
	t.Cleanup(join)
	go func() { defer close(done); run() }()
	f.entered(t)
	return join
}

func (f *heldForge) LookupPR(ctx context.Context, repo string, number int) (forge.PR, error) {
	f.started <- struct{}{}
	<-f.release
	return f.mergeForge.LookupPR(ctx, repo, number)
}

// entered waits until a lookup is being held.
func (f *heldForge) entered(t *testing.T) {
	t.Helper()
	select {
	case <-f.started:
	case <-time.After(10 * time.Second):
		t.Fatal("no forge read started")
	}
}

func newHeldForge() *heldForge {
	mergeable := true
	pr := forge.PR{Number: 42, Status: "open", URL: "https://github.com/team/repo/pull/42", HeadSHA: "abc", Mergeable: &mergeable}
	green := forge.CIStatus{State: forge.CIStateSuccess, Checks: []forge.Check{{Name: "tests", State: forge.CIStateSuccess}}}
	return &heldForge{mergeForge: &mergeForge{fakeForge: &fakeForge{pr: pr, checks: green}}, started: make(chan struct{}, 8), release: make(chan struct{})}
}

const (
	prBody    = `"host":"github.com","repo":"team/repo","number":42}`
	otherBody = `"host":"github.com","repo":"other/repo","number":7}`
)

// lockFixture links a PR on a forge that can turn slow, and session s2 to
// another PR that is always healthy.
func lockFixture(t *testing.T) (*fixture, *heldForge) {
	x := ownerFixture(t)
	x.link(t)
	other := ownerLink(t, x)
	other.SessionID, other.Remote.Repo, other.Number = "s2", "other/repo", 7
	if err := x.m.put(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	slow, healthy := newHeldForge(), &fakeForge{pr: x.f.pr, checks: x.f.checks}
	x.m.d.ResolveForge = func(r forge.Remote) (forge.Forge, bool) {
		if r.Repo == "team/repo" {
			return slow, true
		}
		return healthy, true
	}
	return x, slow
}

func (x *fixture) serve(id, path, body string) int {
	method := http.MethodPost
	if body == "" {
		method = http.MethodGet
	}
	w := httptest.NewRecorder()
	moduletest.Mount(x.m).ServeHTTP(w, httptest.NewRequest(method, "/api/session/"+id+"/"+path, strings.NewReader(body)))
	return w.Code
}

// finishes fails the test when f waits for work that is held elsewhere.
func finishes(t *testing.T, name string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Errorf("%s waited for a slow forge or owner", name)
	}
}

func TestSlowForgeReadDoesNotBlockOtherRequests(t *testing.T) {
	for _, holder := range []struct {
		name  string
		watch bool
		run   func(*fixture)
	}{
		{"sweep", true, func(x *fixture) { x.m.sweep(context.Background()) }},
		{"list", false, func(x *fixture) { x.serve("s1", "pull-requests", "") }},
		{"refresh", true, func(x *fixture) { x.serve("s1", "pull-requests?refresh=true", "") }},
		{"watch", false, func(x *fixture) { x.serve("s1", "pull-requests", `{"action":"watch",`+prBody) }},
		{"merge", false, func(x *fixture) { x.serve("s1", "pull-requests", mergeBody) }},
		{"link", false, func(x *fixture) { x.serve("s3", "pull-requests", `{"action":"link","remote":"origin","number":42}`) }},
		{"launch", false, func(x *fixture) {
			_ = x.m.LinkCreated(context.Background(), Target{"opencode", "s3", "/repo", "local", ""}, "origin", 42)
		}},
	} {
		t.Run(holder.name, func(t *testing.T) {
			x, slow := lockFixture(t)
			if holder.watch {
				l := ownerLink(t, x)
				l.Watching, l.Snapshot = true, &Snapshot{SHA: "abc", Checks: forge.CIStatePending}
				if err := x.m.put(t.Context(), l); err != nil {
					t.Fatal(err)
				}
			}
			join := slow.during(t, func() { holder.run(x) })
			for _, req := range []struct {
				name, path, body string
				want             int
			}{
				{"list", "pull-requests", "", 200},
				{"refresh", "pull-requests?refresh=true", "", 200},
				{"checks", "pull-request-checks?host=github.com&repo=other/repo&number=7", "", 200},
				{"feedback", "pull-request-feedback", `{"action":"checks",` + otherBody, 200},
				{"watch", "pull-requests", `{"action":"watch",` + otherBody, 200},
				{"unlink", "pull-requests", `{"action":"unlink",` + otherBody, 204},
			} {
				finishes(t, req.name, func() {
					if got := x.serve("s2", req.path, req.body); got != req.want {
						t.Errorf("%s = %d, want %d", req.name, got, req.want)
					}
				})
				if t.Failed() {
					break
				}
			}
			join()
		})
	}
}

// A read finishing after the user acted must not undo that action or notify.
func TestChangesDuringWatchReadWin(t *testing.T) {
	for _, tt := range []struct {
		name  string
		act   func(*testing.T, *fixture, *heldForge)
		check func(*testing.T, []Link, []string)
	}{
		{"unlink", func(t *testing.T, x *fixture, _ *heldForge) {
			x.request(t, "pull-requests", `{"action":"unlink",`+prBody, 204)
		}, func(t *testing.T, links []Link, sent []string) {
			if len(links) != 0 || len(sent) != 0 {
				t.Errorf("unlinked PR came back or notified: %+v %v", links, sent)
			}
		}},
		{"unwatch", func(t *testing.T, x *fixture, _ *heldForge) {
			x.request(t, "pull-requests", `{"action":"unwatch",`+prBody, 200)
		}, func(t *testing.T, links []Link, sent []string) {
			if len(links) != 1 || links[0].Watching || len(sent) != 0 {
				t.Errorf("stopped watch resumed or notified: %+v %v", links, sent)
			}
		}},
		{"refresh", func(t *testing.T, x *fixture, slow *heldForge) {
			// The refresh sees the same news first; the sweep must not repeat it.
			x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) {
				return &fakeForge{pr: slow.pr, checks: slow.checks}, true
			}
			x.request(t, "pull-requests?refresh=true", "", 200)
		}, func(t *testing.T, links []Link, sent []string) {
			if len(links) != 1 || !links[0].Watching || len(sent) != 1 {
				t.Errorf("want one notice for one change: %+v %v", links, sent)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			x, slow := lockFixture(t)
			l := ownerLink(t, x)
			l.Watching, l.Snapshot = true, &Snapshot{SHA: "abc", Checks: forge.CIStatePending}
			if err := x.m.put(t.Context(), l); err != nil {
				t.Fatal(err)
			}
			join := slow.during(t, func() { x.m.sweep(context.Background()) })
			finishes(t, tt.name, func() { tt.act(t, x, slow) })
			join()
			links, err := x.m.links(t.Context(), "s1")
			if err != nil {
				t.Fatal(err)
			}
			tt.check(t, links, x.sent)
		})
	}
}

// A merge or unlink that lands while a watch is starting wins over the read
// taken before it.
func TestChangesDuringWatchStartWin(t *testing.T) {
	for _, tt := range []struct {
		name string
		act  func(*fixture) error
		want int
	}{
		{"unlinked", func(x *fixture) error {
			l, err := x.m.storedLink(context.Background(), Link{SessionID: "s1", Remote: forge.Remote{Host: "github.com", Repo: "team/repo"}, Number: 42})
			if err != nil {
				return err
			}
			return x.m.remove(context.Background(), l)
		}, 404},
		{"merged", func(x *fixture) error {
			l := Link{Remote: forge.Remote{Host: "github.com", Repo: "team/repo"}, Number: 42}
			return x.m.saveMergedLinks(context.Background(), l, forge.PR{Number: 42, Status: "merged"})
		}, 409},
		{"stopped", func(x *fixture) error {
			if code := x.serve("s1", "pull-requests", `{"action":"unwatch",`+prBody); code != 200 {
				return fmt.Errorf("unwatch = %d", code)
			}
			return nil
		}, 409},
		{"already watching", func(x *fixture) error {
			links, err := x.m.links(context.Background(), "s1")
			if err != nil {
				return err
			}
			links[0].Watching = true
			return x.m.put(context.Background(), links[0])
		}, 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			x, slow := lockFixture(t)
			var code int
			join := slow.during(t, func() { code = x.serve("s1", "pull-requests", `{"action":"watch",`+prBody) })
			if err := tt.act(x); err != nil {
				t.Fatal(err)
			}
			join()
			if code != tt.want {
				t.Fatalf("watch = %d, want %d", code, tt.want)
			}
			if len(x.m.starts) != 0 {
				t.Fatalf("%d finished watch starts are still tracked", len(x.m.starts))
			}
		})
	}
}

// A refresh whose PR lookup predates another read must not move the watch back
// to the older head, or that head's news would be sent and the newer repeated.
func TestStaleRefreshDoesNotRollBackWatch(t *testing.T) {
	x, slow := lockFixture(t)
	l := ownerLink(t, x)
	l.Watching, l.Snapshot = true, &Snapshot{SHA: "abc", Checks: forge.CIStatePending}
	if err := x.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	var code int
	join := slow.during(t, func() { code = x.serve("s1", "pull-requests?refresh=true", "") })
	newer := slow.pr
	newer.HeadSHA = "def"
	x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) {
		return &fakeForge{pr: newer, checks: slow.checks}, true
	}
	x.m.sweep(t.Context())
	join()
	if code != 200 {
		t.Fatalf("refresh = %d", code)
	}
	x.m.sweep(t.Context())
	if got := ownerLink(t, x); got.Snapshot.SHA != "def" || got.PR.HeadSHA != "def" || len(x.sent) != 1 {
		t.Fatalf("watch head %q, link head %q, notices %v", got.Snapshot.SHA, got.PR.HeadSHA, x.sent)
	}
}

// Stopping the watch wins over the refresh, but the merge that refresh found is
// still what the user must see.
func TestRefreshStoppedMeanwhileStillShowsMerge(t *testing.T) {
	x, slow := lockFixture(t)
	l := ownerLink(t, x)
	l.Watching, l.Snapshot = true, &Snapshot{SHA: "abc", Checks: forge.CIStatePending}
	if err := x.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	slow.pr.Status = "merged"
	var body string
	join := slow.during(t, func() {
		w := httptest.NewRecorder()
		moduletest.Mount(x.m).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/session/s1/pull-requests?refresh=true", nil))
		body = w.Body.String()
	})
	finishes(t, "unwatch", func() {
		if got := x.serve("s1", "pull-requests", `{"action":"unwatch",`+prBody); got != 200 {
			t.Errorf("unwatch = %d, want 200", got)
		}
	})
	join()
	if !strings.Contains(body, `"status":"merged"`) || !strings.Contains(body, `"watching":false`) || len(x.sent) != 0 {
		t.Fatalf("refresh = %s, notices %v", body, x.sent)
	}
}

func TestLinkDuringMergeStartsMerged(t *testing.T) {
	for name, link := range map[string]func(*fixture){
		"link": func(x *fixture) { x.serve("s3", "pull-requests", `{"action":"link","remote":"origin","number":42}`) },
		"launch": func(x *fixture) {
			_ = x.m.LinkCreated(context.Background(), Target{"opencode", "s3", "/repo", "local", ""}, "origin", 42)
		},
	} {
		t.Run(name, func(t *testing.T) {
			x, slow := lockFixture(t)
			join := slow.during(t, func() { link(x) })
			if err := x.m.recordMerge(t.Context(), ownerLink(t, x), forge.PR{Number: 42, Status: "merged"}); err != nil {
				t.Fatal(err)
			}
			join()
			links, err := x.m.links(t.Context(), "s3")
			if err != nil || len(links) != 1 || links[0].PR.Status != "merged" {
				t.Fatalf("new link missed the confirmed merge: %+v %v", links, err)
			}
		})
	}
}

// The forge has merged already, so waiting for the mutex must not use up the
// time to save that.
func TestRecordMergeOutlastsAHeldMutex(t *testing.T) {
	x, _ := lockFixture(t)
	x.m.mu.Lock()
	saved := make(chan error, 1)
	l := ownerLink(t, x)
	go func() { saved <- x.m.recordMerge(context.Background(), l, forge.PR{Number: 42, Status: "merged"}) }()
	time.Sleep(5200 * time.Millisecond)
	x.m.mu.Unlock()
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	if got := ownerLink(t, x); got.PR.Status != "merged" {
		t.Fatalf("saved status = %q", got.PR.Status)
	}
}

func TestRateLimitKeepsLaterHostDeadline(t *testing.T) {
	x, slow := lockFixture(t)
	slow.limited = true
	l := ownerLink(t, x)
	l.Watching = true
	if err := x.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	join := slow.during(t, func() { x.m.sweep(context.Background()) })
	later := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	x.m.mu.Lock()
	x.m.paused[watchHost(l)] = later
	x.m.mu.Unlock()
	join()
	if got := ownerLink(t, x); !x.m.pausedUntil(watchHost(l)).Equal(later) || got.NextAt != later.UnixMilli() {
		t.Fatalf("host pause shortened: next poll %s, want %s", time.UnixMilli(got.NextAt), later)
	}
}

type slowOwner struct{ started, release chan struct{} }

func (o slowOwner) PullRequestOperation(_ context.Context, req platforms.PullRequestRequest) (platforms.PullRequestResponse, error) {
	if req.Operation == "import" {
		o.started <- struct{}{}
		<-o.release
	}
	return platforms.PullRequestResponse{Status: 200, ContentType: "application/json", Body: []byte(`{"pullRequests":[]}`)}, nil
}

func TestSlowLegacyTransferDoesNotBlockOtherRemoteRequests(t *testing.T) {
	x := newFixture(t)
	x.link(t)
	owner := slowOwner{started: make(chan struct{}, 8), release: make(chan struct{})}
	x.m.d.Remote = func(Target) (platforms.PullRequestWorkflow, error) { return owner, nil }
	held := make(chan struct{})
	release := sync.OnceFunc(func() { close(owner.release) })
	t.Cleanup(func() { release(); <-held })
	go func() { defer close(held); x.m.sweep(context.Background()) }()
	select {
	case <-owner.started:
	case <-time.After(10 * time.Second):
		t.Fatal("no transfer started")
	}
	finishes(t, "list of another remote session", func() {
		if got := x.serve("s2", "pull-requests", ""); got != 200 {
			t.Errorf("list = %d, want 200", got)
		}
	})
	release()
	<-held
	if links, err := x.m.links(t.Context(), ""); err != nil || len(links) != 0 {
		t.Fatalf("transferred link left on the hub: %+v %v", links, err)
	}
}
