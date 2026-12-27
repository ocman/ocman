package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/autoapprove"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

type cachedNotifyPlatform struct{ fakePlatform }

// resolvedQuestionPlatform still has a permission, but its question is answered.
type resolvedQuestionPlatform struct{ fakePlatform }

func (p *resolvedQuestionPlatform) NotificationPrompts(ctx context.Context, id string) ([]platforms.LivePrompt, []platforms.LivePrompt, error) {
	permissions, err := p.ListPermissions(ctx, id)
	return permissions, nil, err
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
	rows := []db.Session{{ID: "parent", Platform: "fake", PendingPermission: true, PendingQuestion: true}}
	if _, err := s.notificationEntriesForSessions(t.Context(), rows, true, false); err == nil {
		t.Fatal("lookup failure was not reported")
	}
	entries, err := s.notificationEntriesForSessions(t.Context(), rows, false, false)
	if err != nil || len(entries) != 1 {
		t.Fatalf("browser entries = %+v, %v", entries, err)
	}
	entry := entries[0]
	if !entry.PendingPermission || !entry.PendingQuestion || entry.Permissions != nil || entry.Questions != nil {
		t.Fatalf("lookup failure hid pending child prompts: %+v", entry)
	}
}

// A prompt without an identity fails push but leaves the browser the others.
func TestNotifyKeepsIdentifiedPromptsBesideMalformedOne(t *testing.T) {
	s := testServer(t)
	s.registry.Register(&cachedNotifyPlatform{fakePlatform{PlatformID: "fake"}})
	rows := []db.Session{{ID: "parent", Platform: "fake", PendingPermission: true, PendingQuestion: true}}
	if _, err := s.notificationEntriesForSessions(t.Context(), rows, true, false); err == nil {
		t.Fatal("malformed prompt was not reported")
	}
	entries, err := s.notificationEntriesForSessions(t.Context(), rows, false, false)
	if err != nil || len(entries) != 1 {
		t.Fatalf("browser entries = %+v, %v", entries, err)
	}
	permissions, questions := entries[0].Permissions, entries[0].Questions
	if permissions == nil || len(*permissions) != 1 || (*permissions)[0].RequestID != "p1" || questions == nil || len(*questions) != 1 || (*questions)[0].RequestID != "q1" {
		t.Fatalf("identified prompts = %+v, %+v", permissions, questions)
	}
}

func TestNotifyDeferredPermissionDoesNotTurnResolvedQuestionIntoCompletion(t *testing.T) {
	s := testServer(t).WithAutoApproveDefault(true)
	s.autoapproveMod.set(s.newAutoapproveModule(autoapprove.Deps{
		DefaultEnabled: true, SessionDir: func(string) (string, error) { return "/repo", nil },
	}))
	adapter := &resolvedQuestionPlatform{fakePlatform{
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

// remoteNotifyPlatform answers its session list, then stalls on permissions,
// like an owner whose agent runtime is stuck.
type remoteNotifyPlatform struct {
	*remoteCompactTestPlatform
	stall                      bool
	reading                    chan struct{} // closed once the stalled read runs
	permissions                []platforms.LivePrompt
	permissionReads, questions atomic.Int64
}

func (p *remoteNotifyPlatform) ListPermissions(ctx context.Context, _ string) ([]platforms.LivePrompt, error) {
	p.permissionReads.Add(1)
	if p.stall {
		close(p.reading)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if p.reading != nil {
		select {
		case <-p.reading:
		case <-ctx.Done():
		}
	}
	return p.permissions, ctx.Err()
}

func (p *remoteNotifyPlatform) ListQuestions(context.Context, string) ([]platforms.LivePrompt, error) {
	p.questions.Add(1)
	if p.stall {
		return nil, errors.New("offline")
	}
	return []platforms.LivePrompt{{"id": "q1", "sessionID": "child"}}, nil
}

func newRemoteNotifyPlatform(id string, rows ...db.Session) *remoteNotifyPlatform {
	return &remoteNotifyPlatform{remoteCompactTestPlatform: &remoteCompactTestPlatform{fakePlatform: &fakePlatform{PlatformID: id}, rows: rows},
		permissions: []platforms.LivePrompt{{"id": "p1", "sessionID": "child", platforms.NotificationDeferredField: false}}}
}

func pendingRow(id string, permission, question bool) db.Session {
	return db.Session{ID: id, Status: db.StatusWaiting, PendingPermission: permission, PendingQuestion: question, TimeUpdated: time.Now().UnixMilli()}
}

func TestNotifyStalledRemoteDoesNotBlockHealthyOwner(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	stalled := newRemoteNotifyPlatform("r-box:opencode", pendingRow("same", true, true))
	stalled.stall, stalled.reading = true, make(chan struct{})
	healthy := newRemoteNotifyPlatform("r-other:opencode", pendingRow("same", true, false))
	healthy.reading = stalled.reading // Only overlapping reads can both answer.
	reg.Register(stalled)
	reg.Register(healthy)
	// The request has no deadline of its own; this one only ends a broken run.
	ctx, cancel := context.WithTimeout(t.Context(), 2*remoteFanoutTimeout)
	defer cancel()
	entries, err := s.notificationEntries(ctx, 0, 500)
	if ctx.Err() != nil {
		t.Fatal("stalled remote escaped the notify prompt budget")
	}
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	for _, entry := range entries {
		if entry.Platform == string(stalled.ID()) {
			if !entry.PendingPermission || !entry.PendingQuestion || entry.Permissions != nil || entry.Questions != nil {
				t.Errorf("unread prompts were hidden: %+v", entry)
			}
		} else if entry.Permissions == nil || len(*entry.Permissions) != 1 {
			t.Errorf("healthy owner lost its prompt: %+v", entry)
		}
	}
}

func TestNotifyReadsEachPendingRowOnce(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := newRemoteNotifyPlatform("r-box:opencode",
		pendingRow("permission", true, false), pendingRow("both", true, true), pendingRow("question", false, true), pendingRow("finished", false, false))
	reg.Register(p)
	for name, read := range map[string]func() (int, error){
		"browser": func() (int, error) {
			entries, err := s.notificationEntries(t.Context(), 0, 500)
			return len(entries), err
		},
		"push": func() (int, error) {
			rows, err := s.pushSnapshot(t.Context())
			return len(rows), err
		},
	} {
		p.permissionReads.Store(0)
		p.questions.Store(0)
		if n, err := read(); err != nil || n != 4 {
			t.Fatalf("%s = %d entries, %v", name, n, err)
		}
		if permissions, questions := p.permissionReads.Load(), p.questions.Load(); permissions != 2 || questions != 2 {
			t.Errorf("%s read permissions %d and questions %d times, want 2 pending rows of each once", name, permissions, questions)
		}
	}
}
