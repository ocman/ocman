package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/prworkflow"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

type openPRForge struct{ forge.Forge }

func (openPRForge) LookupPR(context.Context, string, int) (forge.PR, error) {
	return forge.PR{Number: 42, Status: "open", Title: "Switched PR"}, nil
}

// A switched remote conversation's PR calls reach the owner as its active
// execution there, which the destination adapter knows, together with the
// conversation. The owner keys the link by the conversation and routes its
// notices to the execution.
func TestSwitchedRemoteConversationPRCallsUseOwnerExecution(t *testing.T) {
	owner, hub := testServer(t), testServer(t)
	root, binding := "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	owner.registry.Register(canonicalFake{&fakePlatform{PlatformID: "fake", SessionFn: func(id string) (*platforms.SessionDetail, error) {
		if id != binding {
			return nil, platforms.ErrNotFound
		}
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/repo"}}, nil
	}}})
	resolve := func(forge.Remote) (forge.Forge, bool) { return openPRForge{}, true }
	owner.prWorkflowMod.set(prworkflow.New(prworkflow.Deps{DB: owner.stateDB, Target: owner.prTarget, Platform: owner.prPlatform, Owner: owner.prOwner, ResolveForge: resolve}))
	hub.prWorkflowMod.set(prworkflow.New(prworkflow.Deps{DB: hub.stateDB, Target: hub.prTarget, Platform: hub.prPlatform, Owner: hub.prOwner, Remote: hub.remotePRWorkflow, ResolveForge: resolve}))
	connectPROwner(t, owner, hub, "r-machine:fake", func(platforms.PullRequestRequest) bool { return true })
	if _, err := hub.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'r-machine:old',0,1),(?,1,?,'r-machine:fake',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	call := func(method, body string) *httptest.ResponseRecorder {
		// Canonical identity resolution is covered elsewhere; these IDs are
		// not catalogued, so call the module's handlers directly.
		return moduletest.Do(moduletest.Mount(hub.prWorkflowModule()), method, "/api/session/"+root+"/pull-requests?platform=r-machine:fake", body, "127.0.0.1:1")
	}
	if w := call(http.MethodPost, `{"action":"link","number":42,"host":"github.com","repo":"team/repo"}`); w.Code != http.StatusOK {
		t.Fatalf("link: %d %s", w.Code, w.Body.String())
	}
	var stored, route string
	if err := owner.stateDB.SQL().QueryRow(`SELECT session_id FROM session_pull_request`).Scan(&stored); err != nil || stored != root {
		t.Fatalf("owner link %q %v", stored, err)
	}
	if err := owner.stateDB.SQL().QueryRow(`SELECT session_id||'>'||platform||'/'||execution FROM pr_conversation_route`).Scan(&route); err != nil || route != root+">fake/"+binding {
		t.Fatalf("owner route %q %v", route, err)
	}
	w := call(http.MethodGet, "")
	var listed struct {
		PullRequests []prworkflow.Link `json:"pullRequests"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil || w.Code != http.StatusOK || len(listed.PullRequests) != 1 {
		t.Fatalf("list: %d %s %v", w.Code, w.Body.String(), err)
	}
	if l := listed.PullRequests[0]; l.Platform != "r-machine:fake" || l.SessionID != root || l.RemoteID != "machine" || l.PR.Title != "Switched PR" {
		t.Fatalf("listed link %+v", l)
	}
}

// A remote conversation's link stays under its Ocman ID on the owner through
// two platform switches. The hub keeps listing it on the active platform, and
// each switch tells the owner the new execution, so the owner's next notice
// reaches it without any PR request in between.
func TestRemoteConversationLinkSurvivesSwitches(t *testing.T) {
	const root, a, b = "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002", "ocm_00000000-0000-4000-8000-000000000003"
	owner, hub := testServer(t), testServer(t)
	for platform, id := range map[string]string{"fake": root, "fake2": a, "fake3": b} {
		owner.registry.Register(canonicalFake{&fakePlatform{PlatformID: platform, SessionFn: func(got string) (*platforms.SessionDetail, error) {
			if got != id {
				return nil, platforms.ErrNotFound
			}
			return &platforms.SessionDetail{Session: &db.Session{ID: got, Directory: "/repo"}}, nil
		}}})
	}
	var mu sync.Mutex
	var sent []string
	resolve := func(forge.Remote) (forge.Forge, bool) { return openPRForge{}, true }
	owner.prWorkflowMod.set(prworkflow.New(prworkflow.Deps{DB: owner.stateDB, Target: owner.prTarget, Platform: owner.prPlatform, Owner: owner.prOwner, ResolveForge: resolve,
		Ready: func(context.Context, prworkflow.Target) bool { return true },
		Enqueue: func(_ context.Context, platform string, req platforms.SendMessageRequest) error {
			mu.Lock()
			defer mu.Unlock()
			sent = append(sent, platform+"/"+req.SessionID)
			return nil
		}}))
	hub.prWorkflowMod.set(prworkflow.New(prworkflow.Deps{DB: hub.stateDB, Target: hub.prTarget, Platform: hub.prPlatform, Owner: hub.prOwner, Remote: hub.remotePRWorkflow, ResolveForge: resolve}))
	connectPROwner(t, owner, hub, "r-machine:fake", func(platforms.PullRequestRequest) bool { return true })
	for _, p := range []platforms.ID{"r-machine:fake2", "r-machine:fake3"} {
		waitFor(t, func() bool { _, ok := hub.registry.Get(p); return ok })
	}
	call := func(platform, method, body string) *httptest.ResponseRecorder {
		return moduletest.Do(moduletest.Mount(hub.prWorkflowModule()), method, "/api/session/"+root+"/pull-requests?platform="+platform, body, "127.0.0.1:1")
	}
	if w := call("r-machine:fake", http.MethodPost, `{"action":"link","number":42,"host":"github.com","repo":"team/repo"}`); w.Code != http.StatusOK {
		t.Fatalf("link: %d %s", w.Code, w.Body.String())
	}
	var ownerRow string
	if err := owner.stateDB.SQL().QueryRow(`SELECT session_id FROM session_pull_request`).Scan(&ownerRow); err != nil || ownerRow != root {
		t.Fatalf("owner link %q %v", ownerRow, err)
	}
	for seq, step := range []struct{ platform, binding, delivered string }{{"r-machine:fake2", a, "fake2/" + a}, {"r-machine:fake3", b, "fake3/" + b}} {
		// Commit the switch the way SwitchForSend does, then run its hook.
		if seq == 0 {
			if _, err := hub.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'r-machine:fake',0,1)`, root, root); err != nil {
				t.Fatal(err)
			}
		} else if _, err := hub.stateDB.SQL().Exec(`UPDATE session_segment SET end_count=1 WHERE root=? AND end_count IS NULL`, root); err != nil {
			t.Fatal(err)
		}
		if _, err := hub.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count) VALUES(?,?,?,?,1)`, root, seq+1, step.binding, step.platform); err != nil {
			t.Fatal(err)
		}
		hub.prWorkflowModule().Switched(t.Context(), root, step.platform, step.binding)
		// The owner's watch finds a change; its next sweep delivers it.
		next := time.Now().Add(time.Hour).UnixMilli()
		if _, err := owner.stateDB.SQL().Exec(`UPDATE session_pull_request SET payload=json_set(payload,'$.watching',json('true'),'$.NextAt',?,'$.Pending','PR #42 update: checks failed')`, next); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); owner.prWorkflowModule().Run(ctx) }()
		waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(sent) == seq+1 })
		cancel()
		<-done
		if sent[seq] != step.delivered {
			t.Fatalf("notice after switch %d reached %q, want %q", seq+1, sent[seq], step.delivered)
		}
	}
	w := call("r-machine:fake3", http.MethodGet, "")
	var listed struct {
		PullRequests []prworkflow.Link `json:"pullRequests"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil || len(listed.PullRequests) != 1 {
		t.Fatalf("list after two switches: %d %s %v", w.Code, w.Body.String(), err)
	}
	if l := listed.PullRequests[0]; l.Platform != "r-machine:fake3" || l.SessionID != root || !l.Watching {
		t.Fatalf("listed link %+v", l)
	}
	var rows int
	if err := owner.stateDB.SQL().QueryRow(`SELECT COUNT(*) FROM session_pull_request WHERE session_id=?`, root).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("owner rows %d %v", rows, err)
	}
}

// A link made after a remote conversation switched keeps reaching the
// conversation when it switches back to its first platform, with no PR
// request in between.
func TestRemoteConversationLinkFollowsSwitchBack(t *testing.T) {
	const root, a = "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	owner, hub := testServer(t), testServer(t)
	for platform, id := range map[string]string{"fake": root, "fake2": a} {
		owner.registry.Register(canonicalFake{&fakePlatform{PlatformID: platform, SessionFn: func(got string) (*platforms.SessionDetail, error) {
			if got != id {
				return nil, platforms.ErrNotFound
			}
			return &platforms.SessionDetail{Session: &db.Session{ID: got, Directory: "/repo"}}, nil
		}}})
	}
	// The owner catalogues its own session, which names its platform once no
	// route does.
	catalogue, err := sessioncatalog.New(owner.stateDB)
	if err != nil {
		t.Fatal(err)
	}
	if err := catalogue.MirrorCanonical(t.Context(), sessioncatalog.Session{ID: root, OwnerID: owner.historyOwner, Platform: "fake", SourceKey: "source", Origin: sessioncatalog.User, CreationState: sessioncatalog.Ready}); err != nil {
		t.Fatal(err)
	}
	// Ready only for a session that exists on the platform named.
	ready := func(ctx context.Context, to prworkflow.Target) bool {
		p, ok := owner.registry.Get(platforms.ID(to.Platform))
		if !ok {
			return false
		}
		_, err := p.Session(ctx, to.SessionID, 1, 0)
		return err == nil
	}
	var mu sync.Mutex
	var sent []string
	resolve := func(forge.Remote) (forge.Forge, bool) { return openPRForge{}, true }
	owner.prWorkflowMod.set(prworkflow.New(prworkflow.Deps{DB: owner.stateDB, Target: owner.prTarget, Platform: owner.prPlatform, Owner: owner.prOwner, ResolveForge: resolve, Ready: ready,
		Enqueue: func(_ context.Context, platform string, req platforms.SendMessageRequest) error {
			mu.Lock()
			defer mu.Unlock()
			sent = append(sent, platform+"/"+req.SessionID)
			return nil
		}}))
	hub.prWorkflowMod.set(prworkflow.New(prworkflow.Deps{DB: hub.stateDB, Target: hub.prTarget, Platform: hub.prPlatform, Owner: hub.prOwner, Remote: hub.remotePRWorkflow, ResolveForge: resolve}))
	connectPROwner(t, owner, hub, "r-machine:fake", func(platforms.PullRequestRequest) bool { return true })
	waitFor(t, func() bool { _, ok := hub.registry.Get("r-machine:fake2"); return ok })
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := hub.stateDB.SQL().Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'r-machine:fake',0,1),(?,1,?,'r-machine:fake2',1,NULL)`, root, root, root, a)
	hub.prWorkflowModule().Switched(t.Context(), root, "r-machine:fake2", a)
	w := moduletest.Do(moduletest.Mount(hub.prWorkflowModule()), http.MethodPost, "/api/session/"+root+"/pull-requests?platform=r-machine:fake2", `{"action":"link","number":42,"host":"github.com","repo":"team/repo"}`, "127.0.0.1:1")
	if w.Code != http.StatusOK {
		t.Fatalf("link: %d %s", w.Code, w.Body.String())
	}
	// Switching back reuses the conversation's first execution.
	exec(`UPDATE session_segment SET end_count=2 WHERE root=? AND end_count IS NULL`, root)
	exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count) VALUES(?,2,?,'r-machine:fake',2)`, root, root)
	hub.prWorkflowModule().Switched(t.Context(), root, "r-machine:fake", root)
	next := time.Now().Add(time.Hour).UnixMilli()
	if _, err := owner.stateDB.SQL().Exec(`UPDATE session_pull_request SET payload=json_set(payload,'$.watching',json('true'),'$.NextAt',?,'$.Pending','PR #42 update: checks failed')`, next); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); owner.prWorkflowModule().Run(ctx) }()
	defer func() { cancel(); <-done }()
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(sent) == 1 })
	if sent[0] != "fake/"+root {
		t.Fatalf("notice after switching back reached %q", sent[0])
	}
}
