package prworkflow

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
)

type slowForge struct {
	forge.Forge
	mu      sync.Mutex
	reads   int
	release chan struct{}
	pr      forge.PR
}

func (f *slowForge) LookupPR(ctx context.Context, _ string, _ int) (forge.PR, error) {
	f.mu.Lock()
	f.reads++
	f.mu.Unlock()
	select {
	case <-f.release:
		return f.pr, nil
	case <-ctx.Done():
		return forge.PR{}, ctx.Err()
	}
}

func (f *slowForge) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

type sidebarReply struct {
	PullRequests []Link `json:"pullRequests"`
}

func readSidebar(t *testing.T, x *fixture) sidebarReply {
	t.Helper()
	w := x.request(t, "pull-requests?sidebar=1", "", http.StatusOK)
	var reply sidebarReply
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || len(reply.PullRequests) != 1 {
		t.Fatalf("expected one link: %s (%v)", w.Body, err)
	}
	return reply
}

func TestSidebarMetadataIsServedFromCacheWithinTTL(t *testing.T) {
	x := ownerFixture(t)
	x.link(t)
	now := time.Now()
	x.m.d.Now = func() time.Time { return now }
	before := x.f.reads
	readSidebar(t, x)
	readSidebar(t, x)
	if got := x.f.reads - before; got != 1 {
		t.Fatalf("two reads inside the TTL made %d forge reads, want 1", got)
	}
	now = now.Add(sidebarMetadataTTL + time.Second)
	readSidebar(t, x)
	if got := x.f.reads - before; got != 2 {
		t.Fatalf("a read past the TTL made %d forge reads in total, want 2", got)
	}
}

func TestSlowSidebarLookupAnswersStaleThenPublishes(t *testing.T) {
	old := sidebarMetadataWait
	sidebarMetadataWait = 30 * time.Millisecond
	t.Cleanup(func() { sidebarMetadataWait = old })

	x := ownerFixture(t)
	x.link(t)
	saved := x.f.pr
	fresh := saved
	fresh.Title = "Fresh from the forge"
	slow := &slowForge{release: make(chan struct{}), pr: fresh}
	x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return slow, true }
	updates := make(chan []Link, 1)
	x.m.d.MetadataUpdated = func(links []Link) { updates <- links }

	got := readSidebar(t, x).PullRequests[0]
	if !got.Stale || got.MetadataUnavailable || got.PR.Title != saved.Title {
		t.Fatalf("a slow forge must answer last-known data flagged stale, got %+v", got)
	}
	select {
	case <-updates:
		t.Fatal("published before the forge answered")
	default:
	}

	close(slow.release)
	select {
	case links := <-updates:
		if len(links) != 1 || links[0].PR.Title != fresh.Title || links[0].Stale {
			t.Fatalf("unexpected update %+v", links)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the background lookup never published")
	}

	if got := readSidebar(t, x).PullRequests[0]; got.Stale || got.PR.Title != fresh.Title {
		t.Fatalf("the finished lookup must be served from cache, got %+v", got)
	}
	if slow.readCount() != 1 {
		t.Fatalf("forge reads = %d, want 1", slow.readCount())
	}
}

func TestConcurrentSidebarReadsShareOneForgeLookup(t *testing.T) {
	old := sidebarMetadataWait
	sidebarMetadataWait = 30 * time.Millisecond
	t.Cleanup(func() { sidebarMetadataWait = old })

	x := ownerFixture(t)
	x.link(t)
	slow := &slowForge{release: make(chan struct{}), pr: x.f.pr}
	x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return slow, true }
	for range 3 {
		if got := readSidebar(t, x).PullRequests[0]; !got.Stale {
			t.Fatalf("expected stale while the lookup runs, got %+v", got)
		}
	}
	if slow.readCount() != 1 {
		t.Fatalf("three hovers made %d forge lookups, want 1", slow.readCount())
	}
	close(slow.release)
}

func TestUpdateNoticeCarriesNoLinkedPRData(t *testing.T) {
	l := Link{Platform: "opencode", SessionID: "secret-session", Directory: "/private/checkout", RemoteID: "box",
		Remote: forge.Remote{Host: "github.com", Repo: "team/repo"}, Number: 42,
		PR: forge.PR{Title: "Private title", Body: "Private description", HeadSHA: "abc"}}
	raw, err := UpdateNotice([]Link{l})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(raw); got != `{"pullRequests":[{"host":"github.com","repo":"team/repo","number":42}]}` {
		t.Fatalf("notice must name only the changed PR, got %s", got)
	}
}

func TestSidebarMetadataRejectsExpiredForgeFallbacks(t *testing.T) {
	ctx := prMetadataContext(t.Context(), url.Values{"sidebar": {"1"}}, false)
	if !forgehttp.FreshReads(ctx) {
		t.Fatal("sidebar reads must reject an expired stale snapshot instead of verifying old heads")
	}
}
