package prworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/github"
	"github.com/ocman/ocman/internal/platforms"
)

type workflowBridge struct {
	owner      *fixture
	err        error
	lostAck    bool
	legacyList json.RawMessage
}

func (b *workflowBridge) PullRequestOperation(ctx context.Context, req platforms.PullRequestRequest) (platforms.PullRequestResponse, error) {
	if b.err != nil {
		return platforms.PullRequestResponse{}, b.err
	}
	if req.Operation == "list" && refreshRequested(req.Query) && b.legacyList != nil {
		return platforms.PullRequestResponse{Status: http.StatusOK, ContentType: "application/json", Body: b.legacyList}, nil
	}
	response := b.owner.m.Operation(ctx, "opencode", req)
	if b.lostAck {
		return platforms.PullRequestResponse{}, errors.New("lost acknowledgement")
	}
	return response, nil
}

func ownerFixture(t *testing.T) *fixture {
	x := newFixture(t)
	x.m.d.Platform = platformOf("opencode")
	x.m.d.Target = func(_ http.ResponseWriter, _ *http.Request, id string) (Target, bool) {
		return Target{"opencode", id, "/repo", "local", ""}, true
	}
	x.m.d.Enqueue = func(_ context.Context, platform string, req platforms.SendMessageRequest) error {
		if platform != "opencode" {
			t.Errorf("delivery escaped owner: %s", platform)
		}
		x.sent = append(x.sent, req.Message)
		return nil
	}
	return x
}

func bridgeFixtures(t *testing.T) (*fixture, *fixture, *workflowBridge) {
	hub, owner := newFixture(t), ownerFixture(t)
	bridge := &workflowBridge{owner: owner}
	hub.m.d.Remote = func(Target) (platforms.PullRequestWorkflow, error) { return bridge, nil }
	return hub, owner, bridge
}

func ownerLink(t *testing.T, owner *fixture) Link {
	t.Helper()
	links, err := owner.m.links(t.Context(), "s1")
	if err != nil || len(links) != 1 {
		t.Fatalf("owner links=%+v err=%v", links, err)
	}
	return links[0]
}

func TestSidebarLinkedPRReadsDoNotCallOwner(t *testing.T) {
	hub, owner, bridge := bridgeFixtures(t)
	hub.link(t)
	owner.f.pr.Title = "Owner metadata must not be read"
	hub.f.pr.Title = "Metadata from hub"
	hub.f.checks.State = forge.CIStateSuccess
	response := owner.m.Operation(t.Context(), "opencode", platforms.PullRequestRequest{Operation: "sidebar-links"})
	var snapshot []platforms.PullRequestSidebarLink
	if err := json.Unmarshal(response.Body, &snapshot); err != nil || len(snapshot) != 1 {
		t.Fatalf("snapshot=%s err=%v", response.Body, err)
	}
	bridge.err = platforms.ErrRemoteOffline
	const sidebar = "?platform=r-box:opencode&sidebar=1"
	hub.request(t, "pull-requests"+sidebar, "", http.StatusServiceUnavailable)
	hub.request(t, "pull-requests"+sidebar+"&snapshot=true", "", http.StatusServiceUnavailable)
	hub.request(t, "pull-request-checks"+sidebar+"&number=0", "", http.StatusBadRequest)
	hub.m.d.SidebarLinks = func(string) ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus) {
		return snapshot, platforms.PRSidebarReady
	}
	before := hub.f.reads
	saved := hub.request(t, "pull-requests"+sidebar+"&snapshot=true", "", http.StatusOK)
	if !strings.Contains(saved.Body.String(), snapshot[0].PR.Title) || !strings.Contains(saved.Body.String(), "r-box:opencode") || hub.f.reads != before {
		t.Fatalf("expected saved remote PR without a live read, got %s (%d new reads)", saved.Body, hub.f.reads-before)
	}
	listed := hub.request(t, "pull-requests"+sidebar+"&refresh=true", "", http.StatusOK)
	if !strings.Contains(listed.Body.String(), "Metadata from hub") || !strings.Contains(listed.Body.String(), "r-box:opencode") {
		t.Fatalf("links = %s", listed.Body)
	}
	checks := hub.request(t, "pull-request-checks"+sidebar+"&number=42&host=github.com&repo=team/repo&sha=abcd", "", http.StatusOK)
	if !strings.Contains(checks.Body.String(), `"state":"success"`) {
		t.Fatalf("checks = %s", checks.Body)
	}
	hub.request(t, "pull-request-checks"+sidebar+"&number=42&host=github.com&repo=other/repo&sha=abcd", "", http.StatusNotFound)
}

func TestOwnerWorkflowHasSameLocalAndRemoteActions(t *testing.T) {
	hub, owner, bridge := bridgeFixtures(t)
	hub.link(t)
	hub.watch(t)
	if l := ownerLink(t, owner); !l.Watching || l.RemoteID != "local" || l.Platform != "" {
		t.Fatalf("owner link=%+v", l)
	}
	response := hub.request(t, "pull-requests", "", 200)
	var listed struct {
		PullRequests []Link `json:"pullRequests"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &listed); err != nil || len(listed.PullRequests) != 1 || listed.PullRequests[0].Platform != "r-box:opencode" || listed.PullRequests[0].RemoteID != "box" {
		t.Fatalf("hub result=%s err=%v", response.Body, err)
	}
	hub.request(t, "pull-request-checks?number=42&host=github.com&repo=team/repo&sha=abcd", "", 200)
	hub.request(t, "pull-request-feedback", `{"action":"checks","number":42,"host":"github.com","repo":"team/repo"}`, 200)
	owner.f.checks = forge.CIStatus{State: forge.CIStateFailure, Checks: []forge.Check{{Name: "tests", State: forge.CIStateFailure}}}
	hub.m.sweep(t.Context())
	owner.m.sweep(t.Context())
	if len(hub.sent) != 0 || hub.f.reads != 1 || len(owner.sent) != 1 {
		t.Fatalf("hub reads=%d sends=%v owner sends=%v", hub.f.reads, hub.sent, owner.sent)
	}
	bridge.err = platforms.ErrRemoteOffline
	hub.request(t, "pull-requests", "", 503)
	bridge.err = nil
	hub.request(t, "pull-requests", `{"action":"unwatch","number":42,"host":"github.com","repo":"team/repo"}`, 200)
	if ownerLink(t, owner).Watching {
		t.Fatal("unwatch did not reach owner")
	}
	hub.request(t, "pull-requests", `{"action":"unlink","number":42,"host":"github.com","repo":"team/repo"}`, 204)
	links, err := owner.m.links(t.Context(), "s1")
	if err != nil || len(links) != 0 {
		t.Fatalf("unlink: %+v %v", links, err)
	}
}

func TestRemoteLinkedPRListUsesHubForge(t *testing.T) {
	hub, owner, bridge := bridgeFixtures(t)
	hub.link(t)
	hub.watch(t)
	saved := ownerLink(t, owner)
	owner.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return nil, false }
	hub.f.pr.Title = "Live title from hub"
	const path = "pull-requests?platform=r-box:opencode&host=github.com&repo=team/repo&number=42"
	read := func(query, title string, unavailable bool) {
		t.Helper()
		w := hub.request(t, query, "", http.StatusOK)
		var result struct{ PullRequests []Link }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.PullRequests) != 1 {
			t.Fatalf("expected one linked PR, got %s (%v)", w.Body, err)
		}
		l := result.PullRequests[0]
		if l.Platform != "r-box:opencode" || l.RemoteID != "box" || !l.Watching || l.PR.Title != title || l.MetadataUnavailable != unavailable {
			t.Fatalf("unexpected linked PR: %+v", l)
		}
	}
	read(path+"&background=true", saved.PR.Title, false)
	if hub.f.reads != 0 {
		t.Fatal("background read consulted the hub forge")
	}
	read(path, hub.f.pr.Title, false)
	read(path+"&refresh=1", hub.f.pr.Title, false)
	hub.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return nil, false }
	read(path, saved.PR.Title, true)
	if l := ownerLink(t, owner); !l.Watching || l.PR.Title != saved.PR.Title {
		t.Fatalf("metadata read changed the owner's saved link: %+v", l)
	}
	bridge.err = platforms.ErrRemoteOffline
	hub.request(t, path, "", http.StatusServiceUnavailable)
}

func TestRemoteLinkedPRRefreshProcessesWatchOnOwner(t *testing.T) {
	hub, owner, _ := bridgeFixtures(t)
	hub.link(t)
	hub.watch(t)
	saved := ownerLink(t, owner)
	saved.NextAt = owner.m.now().Add(time.Hour).UnixMilli()
	if err := owner.m.put(t.Context(), saved); err != nil {
		t.Fatal(err)
	}
	owner.f.pr.Status = "closed"
	ordinary := hub.request(t, "pull-requests", "", http.StatusOK)
	if !strings.Contains(ordinary.Body.String(), `"watching":true`) || len(owner.sent) != 0 {
		t.Fatalf("ordinary read advanced watch: %s (%v)", ordinary.Body, owner.sent)
	}
	refreshed := hub.request(t, "pull-requests?refresh=1", "", http.StatusOK)
	if !strings.Contains(refreshed.Body.String(), `"status":"closed"`) || !strings.Contains(refreshed.Body.String(), `"watching":false`) ||
		strings.Contains(refreshed.Body.String(), `"freshMetadata"`) || ownerLink(t, owner).Watching || len(owner.sent) != 1 || len(hub.sent) != 0 || hub.f.reads != 1 {
		t.Fatalf("explicit refresh did not stop the owner watch: %s (owner notices: %v; hub notices: %v; hub reads: %d)", refreshed.Body, owner.sent, hub.sent, hub.f.reads)
	}
}

func TestRemoteLinkedPRRefreshFallsBackForLegacyOwner(t *testing.T) {
	hub, owner, bridge := bridgeFixtures(t)
	hub.link(t)
	saved := ownerLink(t, owner)
	// Older owners with no forge client return the saved link without any
	// indication of whether metadata was fetched.
	var err error
	bridge.legacyList, err = json.Marshal(map[string][]Link{"pullRequests": {saved}})
	if err != nil {
		t.Fatal(err)
	}
	hub.f.pr.Status = "merged"
	w := hub.request(t, "pull-requests?refresh=1", "", http.StatusOK)
	if !strings.Contains(w.Body.String(), `"status":"merged"`) || hub.f.reads != 1 || ownerLink(t, owner).PR.Status != "open" {
		t.Fatalf("expected fresh hub metadata without changing the saved link: %s (%d hub reads)", w.Body, hub.f.reads)
	}
}

func TestRemoteLinkedPRRefreshDropsLegacyOwnerWarning(t *testing.T) {
	for _, tc := range []struct{ name, saved, want string }{
		{"legacy warning", legacyMetadataUnavailableMessage, ""},
		{"watch error", "checks failed", "checks failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hub, owner, bridge := bridgeFixtures(t)
			hub.link(t)
			saved := ownerLink(t, owner)
			// Older owners put a synthetic warning in lastError when their own
			// lookup fails; the hub's fresh read must not keep it.
			saved.MetadataUnavailable, saved.LastError = true, tc.saved
			var err error
			bridge.legacyList, err = json.Marshal(map[string][]Link{"pullRequests": {saved}})
			if err != nil {
				t.Fatal(err)
			}
			w := hub.request(t, "pull-requests?refresh=1", "", http.StatusOK)
			var out linkList
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.PullRequests) != 1 {
				t.Fatalf("list = %s (%v)", w.Body, err)
			}
			if l := out.PullRequests[0]; l.MetadataUnavailable || l.LastError != tc.want {
				t.Fatalf("link = %+v, want lastError %q and fresh metadata", l, tc.want)
			}
		})
	}
}

func TestRemoteLinkedPRRejectsRateLimitedStaleHubMetadata(t *testing.T) {
	hub, owner, _ := bridgeFixtures(t)
	hub.link(t)
	saved := ownerLink(t, owner)
	saved.PR.Status, saved.PR.Title = "closed", "Newer saved metadata"
	if err := owner.m.put(t.Context(), saved); err != nil {
		t.Fatal(err)
	}
	var limited atomic.Bool
	forgeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/team/repo/pulls/42" {
			t.Errorf("unexpected forge path: %s", r.URL.Path)
		}
		if limited.Load() {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		fmt.Fprint(w, `{"number":42,"state":"open","title":"Old cached metadata"}`)
	}))
	t.Cleanup(forgeServer.Close)
	now := time.Now()
	client := github.NewWithCredentials(forgeServer.URL, t.Name(), github.BudgetClient(forgeServer.Client(), func() time.Time { return now }))
	if _, err := client.LookupPR(github.WithCache(t.Context()), saved.Remote.Repo, saved.Number); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	limited.Store(true)
	owner.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return nil, false }
	hub.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return client, true }
	for _, query := range []string{"?refresh=1", ""} {
		w := hub.request(t, "pull-requests"+query, "", http.StatusOK)
		if !strings.Contains(w.Body.String(), `"status":"closed"`) || !strings.Contains(w.Body.String(), saved.PR.Title) || !strings.Contains(w.Body.String(), `"metadataUnavailable":true`) {
			t.Fatalf("%q: stale hub cache replaced newer saved metadata: %s", query, w.Body)
		}
	}
}

func TestLegacyWatchTransferPreservesProgressAndDoesNotPollOnHub(t *testing.T) {
	hub, owner := newFixture(t), ownerFixture(t)
	hub.link(t)
	hub.watch(t)
	l := hub.only(t)
	l.Pending, l.Failures, l.NextAt, l.CommentWakes = "pending update", 2, 123, 3
	if err := hub.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	reads := hub.f.reads
	bridge := &workflowBridge{owner: owner, lostAck: true}
	hub.m.d.Remote = func(Target) (platforms.PullRequestWorkflow, error) { return bridge, nil }
	hub.m.sweep(t.Context())
	transferred := ownerLink(t, owner)
	if !transferred.Watching || transferred.Pending != l.Pending || transferred.Failures != 2 || transferred.NextAt != 123 || transferred.CommentWakes != 3 || transferred.Snapshot == nil {
		t.Fatalf("lost transfer state: %+v", transferred)
	}
	if hub.f.reads != reads || len(hub.sent) != 0 {
		t.Fatal("hub polled or delivered during transfer")
	}
	// A lost ack must not resurrect a link unlinked on the owner before retry.
	if err := owner.m.remove(t.Context(), transferred); err != nil {
		t.Fatal(err)
	}
	bridge.lostAck = false
	hub.m.sweep(t.Context())
	for _, x := range []*fixture{hub, owner} {
		links, err := x.m.links(t.Context(), "")
		if err != nil || len(links) != 0 {
			t.Fatalf("transfer retry resurrected state: %+v %v", links, err)
		}
	}
}

func TestTransferFailureRetainsHubStateAndFailsClosed(t *testing.T) {
	hub := newFixture(t)
	hub.link(t)
	hub.watch(t)
	hub.m.d.Remote = func(Target) (platforms.PullRequestWorkflow, error) { return nil, platforms.ErrRemoteOffline }
	hub.m.sweep(t.Context())
	hub.request(t, "pull-requests", "", 503)
	if !hub.only(t).Watching {
		t.Fatal("disconnection discarded watch")
	}
	hub.m.d.Remote = func(Target) (platforms.PullRequestWorkflow, error) {
		return &workflowBridge{owner: ownerFixture(t), err: platforms.ErrRemoteOffline}, nil
	}
	hub.request(t, "pull-requests", "", 503)
	if !hub.only(t).Watching {
		t.Fatal("failed transfer discarded watch")
	}
}

func TestOwnerOperationValidationAndCounts(t *testing.T) {
	owner := ownerFixture(t)
	for _, req := range []platforms.PullRequestRequest{
		{Operation: "unknown"},
		{Operation: "created", Body: json.RawMessage(`{}`)},
		{Operation: "import", Body: json.RawMessage(`{}`)},
		{Operation: "change", Body: json.RawMessage(`{}`)},
		{Operation: "checks", Query: url.Values{"sha": {"not-a-sha"}}},
	} {
		if got := owner.m.Operation(t.Context(), "opencode", req); got.Status != 400 {
			t.Fatalf("%s returned %+v", req.Operation, got)
		}
	}
	if err := owner.m.LinkCreated(t.Context(), Target{"opencode", "s1", "/repo", "local", ""}, "origin", 42); err != nil {
		t.Fatal(err)
	}
	l := ownerLink(t, owner)
	l.Watching = true
	if err := owner.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	response := owner.m.Operation(t.Context(), "opencode", platforms.PullRequestRequest{Operation: "counts"})
	if response.Status != 200 || !strings.Contains(string(response.Body), `"s1":1`) {
		t.Fatalf("counts=%+v", response)
	}
	response = owner.m.Operation(t.Context(), "other", platforms.PullRequestRequest{Operation: "counts"})
	if strings.Contains(string(response.Body), "s1") {
		t.Fatalf("cross-platform counts=%s", response.Body)
	}
}

func TestRemoteCreatedLinksAndBodyValidation(t *testing.T) {
	hub, owner, bridge := bridgeFixtures(t)
	target := Target{"r-box:opencode", "s1", "/repo", "box", ""}
	if err := hub.m.LinkCreated(t.Context(), target, "origin", 42, &owner.f.pr); err != nil {
		t.Fatal(err)
	}
	if ownerLink(t, owner).Number != 42 {
		t.Fatal("created link did not reach owner")
	}
	bridge.err = platforms.ErrRemoteOffline
	if err := hub.m.LinkCreated(t.Context(), target, "origin", 42); err == nil {
		t.Fatal("offline creation succeeded")
	}
	bridge.err = nil
	hub.request(t, "pull-requests", `{"action":`, 400)
	hub.request(t, "pull-requests", strings.Repeat("x", 4097), 400)
}
