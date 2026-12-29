package prworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

// Upgrading keys every link by its conversation alone. A link stored under the
// same ID on two platforms keeps the watching row. Only a remote session's hub
// row keeps its platform, which is its route until its owner takes it over.
func TestUpgradeKeysLinksByConversation(t *testing.T) {
	path := statetest.Path(t)
	old := Schema
	old.Migrations = old.Migrations[:2]
	old.Tables = old.Tables[:2]
	db, err := state.Open(path, old)
	if err != nil {
		t.Fatal(err)
	}
	insert := func(platform, id string, number int, watching bool) {
		t.Helper()
		payload := fmt.Sprintf(`{"platform":"stale","sessionId":%q,"remote":{"host":"forge","repo":"o/r"},"number":%d,"watching":%t}`, id, number, watching)
		if _, err := db.SQL().Exec(`INSERT INTO session_pull_request VALUES(?,?,'forge','o/r',?,?)`, platform, id, number, payload); err != nil {
			t.Fatal(err)
		}
	}
	insert("old", "root", 1, false)
	insert("new", "root", 1, true)
	insert("old", "other", 2, false)
	insert("r-box:opencode", "remote", 3, false)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = state.Open(path, Schema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.SQL().Query(`SELECT session_id, number, COALESCE(json_extract(payload,'$.platform'),'-'), json_extract(payload,'$.watching') FROM session_pull_request ORDER BY number`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var id, platform string
		var number int
		var watching bool
		if err := rows.Scan(&id, &number, &platform, &watching); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprint(id, "#", number, " ", platform, " ", watching))
	}
	if want := []string{"root#1 - true", "other#2 - false", "remote#3 r-box:opencode false"}; !slices.Equal(got, want) {
		t.Fatalf("links %q, want %q", got, want)
	}
}

// routedOwner is an owner whose deliveries record the platform and session.
func routedOwner(t *testing.T) (*fixture, *[]string) {
	x := ownerFixture(t)
	var sent []string
	x.m.d.Enqueue = func(_ context.Context, platform string, req platforms.SendMessageRequest) error {
		sent = append(sent, platform+"/"+req.SessionID)
		return nil
	}
	return x, &sent
}

func callOwner(t *testing.T, x *fixture, req platforms.PullRequestRequest, want int) platforms.PullRequestResponse {
	t.Helper()
	response := x.m.Operation(t.Context(), "opencode", req)
	if response.Status != want {
		t.Fatalf("%s: %d %s", req.Operation, response.Status, response.Body)
	}
	return response
}

// An owner keys a hub conversation's links by the conversation and sends its
// notices to the execution the hub last named, including after a switch.
func TestOwnerKeysHubConversationAndRoutesNotices(t *testing.T) {
	x, sent := routedOwner(t)
	link := json.RawMessage(`{"action":"link","remote":"origin","number":42}`)
	response := callOwner(t, x, platforms.PullRequestRequest{Operation: "change", SessionID: "exec-a", Conversation: "conv", Body: link}, http.StatusOK)
	var linked Link
	if err := json.Unmarshal(response.Body, &linked); err != nil || linked.SessionID != "conv" {
		t.Fatalf("linked %+v %v", linked, err)
	}
	if links, _ := x.m.links(t.Context(), "exec-a"); len(links) != 0 {
		t.Fatalf("link stored under the execution: %+v", links)
	}
	l := x.onlyFor(t, "conv")
	l.Pending = "CI failed"
	if err := x.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	x.m.sweep(t.Context())
	// The hub switches the conversation to another platform's execution.
	callOwner(t, x, platforms.PullRequestRequest{Operation: "route", SessionID: "exec-b", Conversation: "conv"}, http.StatusNoContent)
	l = x.onlyFor(t, "conv")
	l.Pending = "CI failed again"
	if err := x.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	x.m.sweep(t.Context())
	// A request made directly on the owner does not change the route.
	x.requestFor(t, "conv", "pull-requests", "", http.StatusOK)
	if _, execution, ok := x.m.route(t.Context(), "conv"); !ok || execution != "exec-b" {
		t.Fatalf("direct request changed the route: %s %v", execution, ok)
	}
	// Switching back to the first platform runs the conversation as itself:
	// the hub names it without a separate conversation.
	callOwner(t, x, platforms.PullRequestRequest{Operation: "list", SessionID: "conv"}, http.StatusOK)
	if _, _, ok := x.m.route(t.Context(), "conv"); ok {
		t.Fatal("route kept after switching back")
	}
	if links, _ := x.m.links(t.Context(), "conv"); len(links) != 1 {
		t.Fatalf("switching back dropped the conversation's link: %+v", links)
	}
	l = x.onlyFor(t, "conv")
	l.Pending = "CI passed"
	if err := x.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	x.m.sweep(t.Context())
	if want := []string{"opencode/exec-a", "opencode/exec-b", "opencode/conv"}; !slices.Equal(*sent, want) {
		t.Fatalf("deliveries %q, want %q", *sent, want)
	}
	// Listing through either execution reads the same conversation.
	for _, execution := range []string{"exec-a", "exec-b"} {
		response := callOwner(t, x, platforms.PullRequestRequest{Operation: "list", SessionID: execution, Conversation: "conv"}, http.StatusOK)
		var listed linkList
		if err := json.Unmarshal(response.Body, &listed); err != nil || len(listed.PullRequests) != 1 {
			t.Fatalf("list via %s: %s %v", execution, response.Body, err)
		}
	}
}

func (x *fixture) onlyFor(t *testing.T, id string) Link {
	t.Helper()
	links, err := x.m.links(t.Context(), id)
	if err != nil || len(links) != 1 {
		t.Fatalf("links for %s = %+v %v", id, links, err)
	}
	return links[0]
}

// Links an earlier build stored under an execution are adopted into the
// conversation the first time the hub names that execution. A link the
// conversation already has wins.
func TestOwnerAdoptsExecutionKeyedLinks(t *testing.T) {
	x, _ := routedOwner(t)
	var changed []string
	x.m.d.Changed = func(platform, id string) { changed = append(changed, platform+"/"+id) }
	put := func(id string, number int, watching bool) {
		t.Helper()
		l := Link{Platform: "opencode", SessionID: id, Number: number, Watching: watching}
		l.Remote.Host, l.Remote.Repo = "github.com", "team/repo"
		if err := x.m.put(t.Context(), l); err != nil {
			t.Fatal(err)
		}
	}
	put("conv", 1, false)
	put("exec-a", 1, true)
	put("exec-a", 2, true)
	changed = nil
	callOwner(t, x, platforms.PullRequestRequest{Operation: "route", SessionID: "exec-a", Conversation: "conv"}, http.StatusNoContent)
	links, err := x.m.links(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range links {
		got = append(got, fmt.Sprint(l.SessionID, "#", l.Number, " ", l.Watching))
	}
	if want := []string{"conv#1 false", "conv#2 true"}; !slices.Equal(got, want) || !slices.Equal(changed, []string{"opencode/conv"}) {
		t.Fatalf("links %q changed %q", got, changed)
	}
	// Naming the same execution again changes nothing.
	changed = nil
	callOwner(t, x, platforms.PullRequestRequest{Operation: "route", SessionID: "exec-a", Conversation: "conv"}, http.StatusNoContent)
	if len(changed) != 0 {
		t.Fatalf("unchanged route announced %q", changed)
	}
}

// A conversation's links are shown and counted on the platform it is active
// on now: the owner's route, else what its ID resolves to, else a remote
// session's saved route.
func TestLinksAreAttributedToTheActivePlatform(t *testing.T) {
	x := newFixture(t)
	x.link(t)
	x.watch(t)
	check := func(want string) {
		t.Helper()
		counts, err := x.m.BackgroundCounts(t.Context())
		if err != nil || len(counts) != 1 || counts[state.Key{Platform: want, SessionID: "s1"}] != 1 {
			t.Fatalf("counts %v %v, want %s", counts, err, want)
		}
		for _, platform := range []string{"r-box:opencode", "r-box:claude", "r-box:codex"} {
			links, _, err := x.m.readPlatformLinks(t.Context(), platform)
			sessions, err2 := x.m.localSessionLinks(t.Context(), platform, "github.com", "team/repo")
			if n := map[bool]int{true: 1}[platform == want]; err != nil || err2 != nil || len(links) != n || len(sessions) != n {
				t.Fatalf("on %s: links %+v sessions %+v %v %v", platform, links, sessions, err, err2)
			}
		}
	}
	check("r-box:opencode")
	x.m.d.Platform = platformOf("r-box:claude")
	check("r-box:claude")
	if err := x.m.setRoute(t.Context(), "s1", "r-box:codex", "exec"); err != nil {
		t.Fatal(err)
	}
	check("r-box:codex")
	// The hub does not know this session, so its saved route applies.
	if _, err := x.m.d.DB.SQL().Exec(`DELETE FROM pr_conversation_route`); err != nil {
		t.Fatal(err)
	}
	x.m.d.Platform = platformOf("")
	check("r-box:opencode")
}

// A platform that cannot be read is an error, never a guess: a notice waits
// and nothing is reported as absent.
func TestUnreadablePlatformIsNotGuessed(t *testing.T) {
	x, sent := routedOwner(t)
	x.link(t)
	l := x.onlyFor(t, "s1")
	l.Pending = "CI failed"
	if err := x.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	x.m.d.Platform = func(context.Context, string) (string, error) { return "", errors.New("unreadable") }
	if _, err := x.m.BackgroundCounts(t.Context()); err == nil {
		t.Error("background counts hid the failure")
	}
	if _, _, err := x.m.readPlatformLinks(t.Context(), "opencode"); err == nil {
		t.Error("platform links hid the failure")
	}
	if _, err := x.m.localSessionLinks(t.Context(), "opencode", "github.com", "team/repo"); err == nil {
		t.Error("linked sessions hid the failure")
	}
	if owned := x.m.ownedHere(t.Context(), []Link{l}); len(owned) != 0 {
		t.Errorf("status refresh claimed %+v", owned)
	}
	list, err := x.m.readOverview(t.Context(), false)
	if err != nil || len(list.rows) != 1 || len(list.rows[0].Sessions) != 1 || list.rows[0].Sessions[0].Reachable {
		t.Errorf("overview = %+v, %v", list.rows, err)
	}
	var changed []string
	x.m.d.Changed = func(platform, id string) { changed = append(changed, platform+"/"+id) }
	l.Platform = "opencode"
	if err := x.m.update(t.Context(), l); err != nil || !slices.Equal(changed, []string{"opencode/s1"}) {
		t.Errorf("saved change announced as %q, %v", changed, err)
	}
	x.m.sweep(t.Context())
	if len(*sent) != 0 || x.onlyFor(t, "s1").Pending == "" {
		t.Fatalf("notice sent to %q without a platform", *sent)
	}
	x.m.d.Platform = platformOf("opencode")
	x.m.sweep(t.Context())
	if !slices.Equal(*sent, []string{"opencode/s1"}) {
		t.Fatalf("retried notice reached %q", *sent)
	}
}

// Saving a link never records where its conversation runs, unless that is the
// route to a remote session.
func TestSavedLinkOmitsLocalPlatform(t *testing.T) {
	x := ownerFixture(t)
	for number, platform := range []string{"", "opencode", "cnx_work", "r-box:opencode"} {
		l := Link{Platform: platform, SessionID: "s1", Number: number + 1, Remote: forge.Remote{Host: "github.com", Repo: "team/repo"}}
		if err := x.m.put(t.Context(), l); err != nil {
			t.Fatal(err)
		}
		var saved string
		if err := x.m.d.DB.SQL().QueryRow(`SELECT COALESCE(json_extract(payload,'$.platform'),'') FROM session_pull_request WHERE number=?`, number+1).Scan(&saved); err != nil {
			t.Fatal(err)
		}
		want := ""
		if platform == "r-box:opencode" {
			want = platform
		}
		if saved != want {
			t.Errorf("%q saved as %q, want %q", platform, saved, want)
		}
	}
}

type recordingWorkflow struct {
	requests []platforms.PullRequestRequest
	status   int
}

func (w *recordingWorkflow) PullRequestOperation(_ context.Context, req platforms.PullRequestRequest) (platforms.PullRequestResponse, error) {
	w.requests = append(w.requests, req)
	return platforms.PullRequestResponse{Status: w.status}, nil
}

// After a switch commits, the hub announces the conversation on its new
// platform and tells a remote owner the new execution. A refusing owner does
// not fail the switch.
func TestSwitchedAnnouncesAndRoutesRemoteOwner(t *testing.T) {
	owner := &recordingWorkflow{status: http.StatusNoContent}
	var changed []string
	m := New(Deps{Changed: func(platform, id string) { changed = append(changed, platform+"/"+id) }, Remote: func(t Target) (platforms.PullRequestWorkflow, error) {
		if t.Platform == "local" {
			return nil, nil
		}
		return owner, nil
	}})
	m.Switched(t.Context(), "conv", "local", "exec-local")
	m.Switched(t.Context(), "conv", "r-box:claude", "exec-b")
	owner.status = http.StatusServiceUnavailable
	m.Switched(t.Context(), "conv", "r-box:codex", "exec-c")
	if want := []string{"local/conv", "r-box:claude/conv", "r-box:codex/conv"}; !slices.Equal(changed, want) {
		t.Fatalf("changed %q", changed)
	}
	if len(owner.requests) != 2 || owner.requests[0].Operation != "route" || owner.requests[0].SessionID != "exec-b" || owner.requests[0].Conversation != "conv" {
		t.Fatalf("owner requests %+v", owner.requests)
	}
}

// The hub names the conversation with every owner call for a switched
// conversation, and only then.
func TestTargetNamesConversationToOwner(t *testing.T) {
	for _, tc := range []struct {
		t       Target
		session string
		conv    string
	}{
		{Target{SessionID: "conv"}, "conv", ""},
		{Target{SessionID: "conv", Execution: "conv"}, "conv", ""},
		{Target{SessionID: "conv", Execution: "exec"}, "exec", "conv"},
	} {
		if got, conv := tc.t.ownerSession(), tc.t.ownerConversation(); got != tc.session || conv != tc.conv {
			t.Errorf("%+v: %s %s", tc.t, got, conv)
		}
	}
	if _, ok := ownerCallFrom(t.Context()); ok {
		t.Fatal("a request without an owner call was marked")
	}
}

// A route that cannot be stored refuses the owner call rather than keying
// the conversation's links by an execution.
func TestOwnerCallFailsWhenRouteCannotBeStored(t *testing.T) {
	x, _ := routedOwner(t)
	if _, err := x.m.d.DB.SQL().Exec(`CREATE TRIGGER no_route BEFORE INSERT ON pr_conversation_route BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	callOwner(t, x, platforms.PullRequestRequest{Operation: "route", SessionID: "exec-a", Conversation: "conv"}, http.StatusInternalServerError)
	if _, _, ok := x.m.route(t.Context(), "conv"); ok {
		t.Fatal("refused route stored")
	}
	// A route that cannot be removed fails the call rather than going stale.
	if _, err := x.m.d.DB.SQL().Exec(`DROP TRIGGER no_route`); err != nil {
		t.Fatal(err)
	}
	callOwner(t, x, platforms.PullRequestRequest{Operation: "route", SessionID: "exec-a", Conversation: "conv"}, http.StatusNoContent)
	l := Link{Platform: "claude", SessionID: "conv", Number: 1}
	if err := x.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	if _, err := x.m.d.DB.SQL().Exec(`CREATE TRIGGER no_delete BEFORE DELETE ON pr_conversation_route BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	callOwner(t, x, platforms.PullRequestRequest{Operation: "list", SessionID: "conv"}, http.StatusInternalServerError)
	if _, _, ok := x.m.route(t.Context(), "conv"); !ok {
		t.Fatal("failed removal dropped the route")
	}
	if err := New(Deps{}).setRoute(t.Context(), "conv", "opencode", "exec"); err == nil {
		t.Fatal("route stored without a database")
	}
}

// Switching back to the first platform leaves no route behind, so a later
// switch made on the owner itself decides where the links are shown.
func TestSwitchBackLeavesOwnerHistoryInCharge(t *testing.T) {
	x, _ := routedOwner(t)
	l := Link{Platform: "claude", SessionID: "conv", Number: 1, Watching: true}
	l.Remote.Host, l.Remote.Repo = "github.com", "team/repo"
	if err := x.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	callOwner(t, x, platforms.PullRequestRequest{Operation: "route", SessionID: "exec-b", Conversation: "conv"}, http.StatusNoContent)
	var changed []string
	x.m.d.Changed = func(platform, id string) { changed = append(changed, platform+"/"+id) }
	callOwner(t, x, platforms.PullRequestRequest{Operation: "list", SessionID: "conv"}, http.StatusOK)
	if _, _, ok := x.m.route(t.Context(), "conv"); ok {
		t.Fatal("route kept after switching back")
	}
	links, _, err := x.m.readPlatformLinks(t.Context(), "opencode")
	if err != nil || len(links) != 1 {
		t.Fatalf("links after switching back: %+v %v", links, err)
	}
	l = links[0]
	if !slices.Equal(changed, []string{"opencode/conv"}) {
		t.Fatalf("after switching back: link on %s, changed %q", l.Platform, changed)
	}
	if to := x.m.deliveryTarget(t.Context(), l); to.Platform != "opencode" || to.SessionID != "conv" {
		t.Fatalf("delivery target %+v", to)
	}
	// The owner switches the conversation itself.
	x.m.d.Platform = platformOf("codex")
	counts, err := x.m.BackgroundCounts(t.Context())
	if err != nil || counts[state.Key{Platform: "codex", SessionID: "conv"}] != 1 {
		t.Fatalf("counts after an owner switch: %v %v", counts, err)
	}
}

// A sweep that read a link before the conversation switched back cannot
// write the platform it ran on back over the switch-back.
func TestBufferedWatchWriteKeepsSwitchBackPlatform(t *testing.T) {
	x, sent := routedOwner(t)
	l := Link{Platform: "claude", SessionID: "conv", Number: 1, Watching: true}
	l.Remote.Host, l.Remote.Repo = "github.com", "team/repo"
	if err := x.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	callOwner(t, x, platforms.PullRequestRequest{Operation: "route", SessionID: "exec-b", Conversation: "conv"}, http.StatusNoContent)
	stale := x.onlyFor(t, "conv")
	callOwner(t, x, platforms.PullRequestRequest{Operation: "list", SessionID: "conv"}, http.StatusOK)
	stale.Pending = "CI failed"
	if err := x.m.update(t.Context(), stale); err != nil {
		t.Fatal(err)
	}
	if l := x.onlyFor(t, "conv"); l.Platform != "" || l.Pending != "CI failed" {
		t.Fatalf("after a buffered write: %+v", l)
	}
	x.m.d.Ready = func(_ context.Context, to Target) bool { return to.Platform == "opencode" }
	x.m.sweep(t.Context())
	if !slices.Equal(*sent, []string{"opencode/conv"}) {
		t.Fatalf("deliveries %q", *sent)
	}
}

// The owner's own dashboard names the execution a hub conversation runs as
// here. It sees and controls the conversation's links through it, and
// cannot change the route.
func TestOwnerDashboardReachesConversationThroughExecution(t *testing.T) {
	x, _ := routedOwner(t)
	link := json.RawMessage(`{"action":"link","remote":"origin","number":42}`)
	callOwner(t, x, platforms.PullRequestRequest{Operation: "change", SessionID: "exec-b", Conversation: "conv", Body: link}, http.StatusOK)
	var listed linkList
	if err := json.Unmarshal(x.requestFor(t, "exec-b", "pull-requests", "", http.StatusOK).Body.Bytes(), &listed); err != nil || len(listed.PullRequests) != 1 || listed.PullRequests[0].SessionID != "conv" {
		t.Fatalf("dashboard list: %+v %v", listed, err)
	}
	x.requestFor(t, "exec-b", "pull-requests", `{"action":"unlink","host":"github.com","repo":"team/repo","number":42}`, http.StatusNoContent)
	if links, _ := x.m.links(t.Context(), ""); len(links) != 0 {
		t.Fatalf("dashboard unlink left %+v", links)
	}
	if _, execution, ok := x.m.route(t.Context(), "conv"); !ok || execution != "exec-b" {
		t.Fatalf("dashboard changed the route: %s %v", execution, ok)
	}
}
