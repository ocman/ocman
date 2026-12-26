package autoapprove

import (
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

// The agent's event for a plugin's own reply must not start a user capture. The
// claim is taken before HandlePermissionReplied returns and released only after
// the row is written, so one of the two checks sees a wrong capture.
func TestObservedPluginReplyStartsNoUserCapture(t *testing.T) {
	store := statetest.Open(t)
	svc := NewService(Deps{Store: store, DefaultEnabled: true, SessionDir: func(string) (string, error) { return "/repo", nil }})
	finish := svc.BeginPluginReply(t.Context(), "fake", platforms.RespondPermissionRequest{
		SessionID: "ses", PermissionID: "per", Reply: "once", ByPlugin: true,
		Prompt: platforms.LivePrompt{"id": "per", "sessionID": "ses", "permission": "bash", "patterns": []any{"git push"}},
	})
	finish(t.Context(), nil)
	svc.HandlePermissionReplied(t.Context(), "ses", "per", "once")
	svc.autoApproveMu.Lock()
	status := svc.autoApprove[autoApproveKey("ses", "per")]
	claimed := status != nil && status.userCaptureStarted
	svc.autoApproveMu.Unlock()
	if claimed {
		t.Error("the plugin's own reply started a user capture")
	}
	row, ok, err := store.ApprovedPermission(t.Context(), "fake", "ses", "per")
	if err != nil || !ok || row.ApprovedBy != state.ApprovalActorPlugin {
		t.Fatalf("recorded %+v (%v), %v", row, ok, err)
	}
}
