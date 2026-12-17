package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/prworkflow"
)

type openPRForge struct{ forge.Forge }

func (openPRForge) LookupPR(context.Context, string, int) (forge.PR, error) {
	return forge.PR{Number: 42, Status: "open", Title: "Switched PR"}, nil
}

// A switched remote conversation's PR calls reach the owner as its active
// execution there. The owner keeps no conversation alias, and its destination
// adapter does not know the public ID taken from the source platform.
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
	owner.prWorkflowMod.set(prworkflow.New(prworkflow.Deps{DB: owner.stateDB, Target: owner.prTarget, Owner: owner.prOwner, ResolveForge: resolve}))
	hub.prWorkflowMod.set(prworkflow.New(prworkflow.Deps{DB: hub.stateDB, Target: hub.prTarget, Owner: hub.prOwner, Remote: hub.remotePRWorkflow, ResolveForge: resolve}))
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
	var stored string
	if err := owner.stateDB.SQL().QueryRow(`SELECT platform||'/'||session_id FROM session_pull_request`).Scan(&stored); err != nil || stored != "fake/"+binding {
		t.Fatalf("owner link %q %v", stored, err)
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
