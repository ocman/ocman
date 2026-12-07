package opencode

import (
	"context"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
)

func TestNotificationPromptsPreservesChildLookupFailure(t *testing.T) {
	parent := "parent"
	a := New(newTestDBWithSessions(t, []testSession{{id: "child", directory: "/repo", parentID: &parent}}), nil, nil, ocapi.Auth{})
	a.ObservePromptAskedFromPort("", 0, "/repo", "permission", platforms.LivePrompt{"id": "p1", "sessionID": "child"})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := a.NotificationPrompts(ctx, parent); err == nil {
		t.Fatal("failed ancestor lookup was reported as an empty successful snapshot")
	}
	a.ObservePromptAskedFromPort("", 0, "/repo", "question", platforms.LivePrompt{"id": "q1", "sessionID": "child"})
	a.ObservePromptResolved("/repo", "permission", "child", "p1")
	if _, _, err := a.NotificationPrompts(ctx, parent); err == nil {
		t.Fatal("failed question ancestor lookup was reported as an empty successful snapshot")
	}
}
