package prworkflow

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/ocman/ocman/internal/platforms"
	"testing"
	"time"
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

// A legacy hub watch moves to the owner under its conversation, and the owner
// records the active execution that receives its notices.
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
	links, err := owner.m.links(t.Context(), "s1")
	if err != nil || len(links) != 1 || !links[0].Watching {
		t.Fatalf("owner links=%+v err=%v", links, err)
	}
	if platform, execution, ok := owner.m.route(t.Context(), "s1"); !ok || platform != "opencode" || execution != "exec1" {
		t.Fatalf("owner route = %s/%s %v", platform, execution, ok)
	}
	if left, _ := hub.m.links(t.Context(), "s1"); len(left) != 0 {
		t.Fatalf("acknowledged import stayed on the hub: %+v", left)
	}
}

func TestNoticeRewrittenBeforeAcknowledgementIsNotRepeated(t *testing.T) {
	x := ownerFixture(t)
	x.link(t)
	l := ownerLink(t, x)
	l.Pending = "CI failed"
	if err := x.m.put(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	x.m.d.Enqueue = func(ctx context.Context, _ string, req platforms.SendMessageRequest) error {
		x.sent = append(x.sent, req.Message)
		if len(x.sent) == 1 {
			// The row is rewritten, notice included, between delivery and
			// acknowledgement.
			moved, err := x.m.links(ctx, "s1")
			if err != nil || len(moved) != 1 {
				t.Fatal(moved, err)
			}
			if err := x.m.remove(ctx, l); err != nil {
				t.Fatal(err)
			}
			moved[0].Platform = "claude"
			if err := x.m.put(ctx, moved[0]); err != nil {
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
	links, err := x.m.links(t.Context(), "s1")
	if err != nil || len(links) != 1 || links[0].Pending != "" {
		t.Fatalf("rewritten notice not acknowledged: %+v %v", links, err)
	}
	var receipts int
	if err := x.m.d.DB.SQL().QueryRow(`SELECT COUNT(*) FROM pr_workflow_import WHERE receipt LIKE 'notice:%'`).Scan(&receipts); err != nil || receipts != 0 {
		t.Fatalf("acknowledgement left %d receipts: %v", receipts, err)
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

func TestUnlinkRejectsALinkRemovedBeforeDeletion(t *testing.T) {
	x := ownerFixture(t)
	x.link(t)
	// The row is removed by a concurrent request between the read and the
	// deletion, so the deletion removes nothing.
	if _, err := x.m.d.DB.SQL().Exec(`CREATE TRIGGER moved BEFORE DELETE ON session_pull_request BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	x.request(t, "pull-requests", `{"action":"unlink","host":"github.com","repo":"team/repo","number":42}`, http.StatusConflict)
	if _, err := x.m.d.DB.SQL().Exec(`DROP TRIGGER moved`); err != nil {
		t.Fatal(err)
	}
	x.request(t, "pull-requests", `{"action":"unlink","host":"github.com","repo":"team/repo","number":42}`, http.StatusNoContent)
}

func TestStaleNoticeReceiptDoesNotSuppressALaterIdenticalNotice(t *testing.T) {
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
			moved, err := x.m.links(ctx, "s1")
			if err != nil || len(moved) != 1 {
				t.Fatal(moved, err)
			}
			if err := x.m.remove(ctx, l); err != nil {
				t.Fatal(err)
			}
			moved[0].Platform = "claude"
			// The row is rewritten and its notice dropped before the
			// delivery is acknowledged.
			moved[0].Pending = ""
			if err := x.m.put(ctx, moved[0]); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	}
	x.m.sweep(t.Context())
	links, err := x.m.links(t.Context(), "s1")
	if err != nil || len(links) != 1 {
		t.Fatal(links, err)
	}
	// A later failure on another commit renders the same text.
	links[0].Pending, links[0].Notice = "CI failed", ""
	if err := x.m.put(t.Context(), links[0]); err != nil {
		t.Fatal(err)
	}
	x.m.sweep(t.Context())
	if len(x.sent) != 2 {
		t.Fatalf("a distinct identical notice was suppressed: %d", len(x.sent))
	}
}

func TestDiscardingANoticeRetiresItsReceipt(t *testing.T) {
	for _, action := range []string{"unwatch", "unlink"} {
		t.Run(action, func(t *testing.T) {
			x := ownerFixture(t)
			x.link(t)
			l := ownerLink(t, x)
			l.Pending, l.Notice = "CI failed", "n1"
			if err := x.m.put(t.Context(), l); err != nil {
				t.Fatal(err)
			}
			if err := x.m.addReceipt(t.Context(), noticeReceipt("n1")); err != nil {
				t.Fatal(err)
			}
			x.request(t, "pull-requests", `{"action":"`+action+`","host":"github.com","repo":"team/repo","number":42}`, map[string]int{"unwatch": http.StatusOK, "unlink": http.StatusNoContent}[action])
			if found, err := x.m.hasReceipt(t.Context(), noticeReceipt("n1")); err != nil || found {
				t.Fatalf("receipt kept=%v err=%v", found, err)
			}
		})
	}
}

func TestLocalSnapshotReadDoesNotWaitForTheWriter(t *testing.T) {
	x := ownerFixture(t)
	x.link(t)
	tx, err := x.m.d.DB.SQL().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE session_pull_request SET payload=payload`); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		x.request(t, "pull-requests?sidebar=1&snapshot=true&platform=opencode", "", http.StatusOK)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("snapshot read waited for the writer")
	}
}
