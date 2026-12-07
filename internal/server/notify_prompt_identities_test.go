package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/autoapprove"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

type cachedNotifyPlatform struct{ fakePlatform }

type emptyCachedNotifyPlatform struct{ fakePlatform }

func (p *emptyCachedNotifyPlatform) NotificationPrompts(context.Context, string) ([]platforms.LivePrompt, []platforms.LivePrompt, error) {
	return nil, nil, nil
}

func (p *cachedNotifyPlatform) NotificationPrompts(context.Context, string) ([]platforms.LivePrompt, []platforms.LivePrompt, error) {
	return []platforms.LivePrompt{{"id": "p1", "sessionID": "child"}, {"id": "malformed"}},
		[]platforms.LivePrompt{{"id": "q1", "sessionID": "grandchild"}}, nil
}

type failedCachedNotifyPlatform struct{ fakePlatform }

func (p *failedCachedNotifyPlatform) NotificationPrompts(context.Context, string) ([]platforms.LivePrompt, []platforms.LivePrompt, error) {
	return nil, nil, errors.New("ancestor lookup failed")
}

func TestNotifyCachedLookupFailurePreservesFlags(t *testing.T) {
	s := testServer(t)
	s.registry.Register(&failedCachedNotifyPlatform{fakePlatform{PlatformID: "fake"}})
	entry := notifyEntry{ID: "parent", PendingPermission: true, PendingQuestion: true}
	if err := s.notifyPromptIdentities(t.Context(), &db.Session{ID: "parent", Platform: "fake"}, &entry); err == nil {
		t.Fatal("lookup failure was not reported")
	}
	if !entry.PendingPermission || !entry.PendingQuestion || entry.Permissions != nil || entry.Questions != nil {
		t.Fatalf("lookup failure hid pending child prompts: %+v", entry)
	}
}

func TestNotifyDeferredPermissionDoesNotTurnResolvedQuestionIntoCompletion(t *testing.T) {
	s := testServer(t).WithAutoApproveDefault(true)
	s.autoapproveMod.set(s.newAutoapproveModule(autoapprove.Deps{
		DefaultEnabled: true, SessionDir: func(string) (string, error) { return "/repo", nil },
	}))
	adapter := &emptyCachedNotifyPlatform{fakePlatform{
		PlatformID: "fake", Caps: platforms.Capabilities{AutoApprove: true},
		SessionList: []db.Session{{ID: "parent", Platform: "fake", Status: db.StatusWaiting, PendingPermission: true, PendingQuestion: true}},
		ListPermissionsFn: func(string) ([]platforms.LivePrompt, error) {
			return []platforms.LivePrompt{{"id": "p1", "sessionID": "parent"}}, nil
		},
	}}
	s.registry.Register(adapter)
	s.aaSvc().SetJudgeDelayMs(30_000)
	s.aaSvc().Ensure("fake", adapter, "parent", "p1", "Bash", nil, map[string]any{"command": "pwd"})
	defer s.aaSvc().Cancel("parent", "p1")
	w := httptest.NewRecorder()
	s.handleSessionsNotify(w, httptest.NewRequest(http.MethodGet, "/api/sessions/notify", nil))
	if w.Code != http.StatusOK || w.Body.String() != "[]\n" {
		t.Fatalf("AI-deferred permission became completion: status=%d body=%s", w.Code, w.Body)
	}
}

type remoteNotifyPlatform struct {
	fakePlatform
	stall bool
}

func (p *remoteNotifyPlatform) ListPermissions(ctx context.Context, _ string) ([]platforms.LivePrompt, error) {
	if p.stall {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return []platforms.LivePrompt{}, nil
}

func (p *remoteNotifyPlatform) ListQuestions(ctx context.Context, _ string) ([]platforms.LivePrompt, error) {
	if p.stall {
		return nil, errors.New("offline")
	}
	return []platforms.LivePrompt{}, nil
}

func TestNotifyIdentitiesStalledRemoteDoesNotBlockHealthyOwner(t *testing.T) {
	s := testServer(t)
	s.registry.Register(&remoteNotifyPlatform{fakePlatform: fakePlatform{PlatformID: "r-box:opencode"}, stall: true})
	s.registry.Register(&cachedNotifyPlatform{fakePlatform{PlatformID: "local"}})
	rows := []db.Session{{ID: "same", Platform: "r-box:opencode"}, {ID: "same", Platform: "local"}}
	entries := []notifyEntry{
		{ID: "same", platform: "r-box:opencode", PendingPermission: true, PendingQuestion: true},
		{ID: "same", platform: "local", PendingPermission: true},
	}
	start := time.Now()
	done := make(chan struct{})
	go func() {
		if err := s.enrichNotifyPrompts(t.Context(), rows, entries); err == nil {
			t.Error("partial enrichment was not reported")
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(remoteFanoutTimeout + time.Second):
		t.Fatal("stalled remote escaped the notify identity budget")
	}
	if time.Since(start) > remoteFanoutTimeout+time.Second || entries[0].Permissions != nil || !entries[0].PendingPermission || entries[1].Permissions == nil {
		t.Fatalf("unbounded or cross-owner enrichment: %+v", entries)
	}
}
