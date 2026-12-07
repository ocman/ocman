package autoapprove

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

// listingPlatform adds a pending-permission list to the fake.
type listingPlatform struct {
	fakePlatform
	prompts []platforms.LivePrompt
	err     error
	lists   int
}

func (p *listingPlatform) ListPermissions(context.Context, string) ([]platforms.LivePrompt, error) {
	p.lists++
	return p.prompts, p.err
}

// Rules apply to a subagent's pending prompt under its own session id, skip
// incomplete entries, and never run on the hub for a remote's prompts.
func TestApplyRulesToPending(t *testing.T) {
	rec := &replyRecorder{}
	local := &listingPlatform{
		fakePlatform: fakePlatform{id: "opencode", rules: map[string][]platforms.PermissionRule{"child": yoloRules}, respondPermissionFn: rec.record},
		prompts: []platforms.LivePrompt{
			{"id": "perm", "permission": "bash", "sessionID": "child", "patterns": []any{"ls"}},
			{"id": "", "permission": "bash"},
			{"id": "no-permission"},
		},
	}
	m := NewModule(ModuleDeps{})
	if m.Name() != "autoapprove" {
		t.Fatal(m.Name())
	}
	m.ApplyRulesToPending(t.Context(), local, "parent")
	if rec.count() != 1 || rec.replies[0].SessionID != "child" || rec.replies[0].PermissionID != "perm" {
		t.Fatalf("replies = %#v", rec.replies)
	}

	remote := &listingPlatform{fakePlatform: fakePlatform{id: "r-host:opencode", rules: local.rules, respondPermissionFn: rec.record}, prompts: local.prompts}
	m.ApplyRulesToPending(t.Context(), remote, "parent")
	if remote.lists != 0 || rec.count() != 1 {
		t.Fatalf("hub acted on a remote's prompts: %d lists, %d replies", remote.lists, rec.count())
	}
	failing := &listingPlatform{fakePlatform: fakePlatform{id: "opencode"}, err: errors.New("down")}
	m.ApplyRulesToPending(t.Context(), failing, "parent") // logged, not fatal
}

// Enabling auto-approve on a remote session leaves judging to its owner.
func TestResumePendingSkipsRemote(t *testing.T) {
	remote := &listingPlatform{fakePlatform: fakePlatform{id: "r-host:opencode"}}
	NewModule(ModuleDeps{}).resumePending(t.Context(), remote, "ses")
	if remote.lists != 0 {
		t.Fatal("hub listed a remote's permissions")
	}
	failing := &listingPlatform{fakePlatform: fakePlatform{id: "opencode"}, err: errors.New("down")}
	NewModule(ModuleDeps{}).resumePending(t.Context(), failing, "ses")
	if failing.lists != 1 {
		t.Fatal("local resume did not list permissions")
	}
}

func TestJudgeModelWithoutJudge(t *testing.T) {
	var nilService *Service
	if p, m := nilService.JudgeModel(); p != "" || m != "" {
		t.Fatal(p, m)
	}
	if p, m := (&Service{}).JudgeModel(); p != "" || m != "" {
		t.Fatal(p, m)
	}
}
