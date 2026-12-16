package prworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/ocman/ocman/internal/platforms"
	"testing"
)

func TestLocalSnapshotReadUsesActiveConversation(t *testing.T) {
	x := ownerFixture(t)
	x.link(t)
	l := ownerLink(t, x)
	l.Platform, l.SessionID, l.PR.Title = "claude", "root", "Active conversation PR"
	if err := x.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	x.m.d.Conversation = func(_ context.Context, platform, id string) (string, string, error) {
		if platform != "opencode" || id != "s1" {
			t.Fatalf("conversation lookup for %s/%s", platform, id)
		}
		return "claude", "root", nil
	}
	w := x.request(t, "pull-requests?sidebar=1&snapshot=true&platform=opencode", "", http.StatusOK)
	var result struct{ PullRequests []Link }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.PullRequests) != 1 || result.PullRequests[0].PR.Title != "Active conversation PR" {
		t.Fatalf("expected the active conversation's PR: %s (%v)", w.Body, err)
	}
	x.m.d.Conversation = func(context.Context, string, string) (string, string, error) {
		return "", "", errors.New("binding unreadable")
	}
	x.request(t, "pull-requests?sidebar=1&snapshot=true&platform=opencode", "", http.StatusInternalServerError)
}

func TestLegacyWatchImportUsesActiveExecution(t *testing.T) {
	hub := newFixture(t)
	hub.link(t)
	hub.watch(t)
	owner := ownerFixture(t)
	hub.m.d.Remote = func(Target) (platforms.PullRequestWorkflow, error) { return &workflowBridge{owner: owner}, nil }
	hub.m.d.Execution = func(context.Context, Target) (string, error) { return "", errors.New("binding unreadable") }
	hub.m.sweep(t.Context())
	if l := hub.only(t); !l.Watching {
		t.Fatal("unresolved import dropped the hub watch")
	}
	hub.m.d.Execution = func(_ context.Context, target Target) (string, error) {
		if target.SessionID != "s1" {
			t.Fatalf("execution lookup for %s", target.SessionID)
		}
		return "exec1", nil
	}
	hub.m.sweep(t.Context())
	links, err := owner.m.links(t.Context(), "opencode", "exec1")
	if err != nil || len(links) != 1 || !links[0].Watching {
		t.Fatalf("owner links=%+v err=%v", links, err)
	}
	if left, _ := hub.m.links(t.Context(), "r-box:opencode", "s1"); len(left) != 0 {
		t.Fatalf("acknowledged import stayed on the hub: %+v", left)
	}
}

func TestNoticeRekeyedBeforeAcknowledgementIsNotRepeated(t *testing.T) {
	x := ownerFixture(t)
	x.link(t)
	l := ownerLink(t, x)
	l.Pending = "CI failed"
	if err := x.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	rekeyed := l
	rekeyed.Platform = "claude"
	x.m.d.Enqueue = func(ctx context.Context, _ string, req platforms.SendMessageRequest) error {
		x.sent = append(x.sent, req.Message)
		if len(x.sent) == 1 {
			// A platform switch moves the row between delivery and acknowledgement.
			if err := x.m.remove(ctx, l); err != nil {
				t.Fatal(err)
			}
			if err := x.m.put(ctx, rekeyed); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	}
	x.m.sweep(t.Context())
	x.m.sweep(t.Context())
	if len(x.sent) != 1 {
		t.Fatalf("notice delivered %d times", len(x.sent))
	}
	links, err := x.m.links(t.Context(), "claude", "s1")
	if err != nil || len(links) != 1 || links[0].Pending != "" {
		t.Fatalf("rekeyed notice not acknowledged: %+v %v", links, err)
	}
	links[0].Pending = "CI failed"
	if err := x.m.put(t.Context(), links[0]); err != nil {
		t.Fatal(err)
	}
	x.m.sweep(t.Context())
	if len(x.sent) != 2 {
		t.Fatalf("a later identical notice was suppressed: %d", len(x.sent))
	}
}

func TestUnlinkRejectsALinkMovedBeforeDeletion(t *testing.T) {
	x := ownerFixture(t)
	x.link(t)
	// The row moves to the conversation's new key between the read and the
	// deletion, so the deletion under the old key removes nothing.
	if _, err := x.m.d.DB.SQL().Exec(`CREATE TRIGGER moved BEFORE DELETE ON session_pull_request BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	x.request(t, "pull-requests", `{"action":"unlink","host":"github.com","repo":"team/repo","number":42}`, http.StatusConflict)
	if _, err := x.m.d.DB.SQL().Exec(`DROP TRIGGER moved`); err != nil {
		t.Fatal(err)
	}
	x.request(t, "pull-requests", `{"action":"unlink","host":"github.com","repo":"team/repo","number":42}`, http.StatusNoContent)
}
