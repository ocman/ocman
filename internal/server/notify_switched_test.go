package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/autoapprove"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// executionOnlyPlatform refuses every ID but its own execution, as an owned
// adapter does for a conversation that started on another platform.
type executionOnlyPlatform struct {
	*compactTestPlatform
	execution              string
	permissions, questions []platforms.LivePrompt
}

func (p *executionOnlyPlatform) check(id string) error {
	if id != p.execution {
		return platforms.ErrHistoryUnavailable
	}
	return nil
}

// cachedPromptsPlatform also reads both prompt kinds at once, as local
// adapters do. A remote only lists them.
type cachedPromptsPlatform struct{ *executionOnlyPlatform }

func (p cachedPromptsPlatform) NotificationPrompts(_ context.Context, id string) ([]platforms.LivePrompt, []platforms.LivePrompt, error) {
	return p.permissions, p.questions, p.check(id)
}

func (p *executionOnlyPlatform) SessionLifecycle(_ context.Context, id string) (*platforms.SessionLifecycle, error) {
	return &platforms.SessionLifecycle{Status: db.StatusDone, LatestMessageRole: "assistant", LatestMessageID: "answer"}, p.check(id)
}

func (p *executionOnlyPlatform) SidebarSessions(context.Context, platforms.SidebarQuery) ([]db.Session, error) {
	return p.rows, nil
}

// A switched conversation is listed under its public ID, which its active
// platform cannot read. One such session must not stop push for the others.
func TestNotificationsReadSwitchedConversationExecution(t *testing.T) {
	const (
		root    = "ocm_00000000-0000-4000-8000-000000000001"
		binding = "ocm_00000000-0000-4000-8000-000000000002"
	)
	for _, platform := range []string{"test", "r-owner:test"} {
		for name, tc := range map[string]struct {
			row                    db.Session
			permissions, questions []platforms.LivePrompt
			key                    string
		}{
			"completed":        {db.Session{Status: db.StatusDone}, nil, nil, "completed:answer"},
			"permission":       {db.Session{Status: db.StatusWaiting, PendingPermission: true}, []platforms.LivePrompt{{"id": "p1", "sessionID": binding, platforms.NotificationDeferredField: false}}, nil, root + ":p1"},
			"question":         {db.Session{Status: db.StatusWaiting, PendingQuestion: true}, nil, []platforms.LivePrompt{{"id": "q1", "sessionID": binding}}, root + ":q1"},
			"child permission": {db.Session{Status: db.StatusWaiting, PendingPermission: true}, []platforms.LivePrompt{{"id": "p2", "sessionID": "child", platforms.NotificationDeferredField: false}}, nil, "child:p2"},
		} {
			t.Run(platform+"/"+name, func(t *testing.T) {
				s, reg := newSessionsTestServer(t)
				s.autoapproveMod.set(s.newAutoapproveModule(autoapprove.Deps{Store: s.stateDB, SessionDir: func(string) (string, error) { return "/repo", nil }}))
				ctx, now := t.Context(), time.Now().UnixMilli()
				tc.row.ID, tc.row.Platform, tc.row.TimeUpdated = binding, platform, now
				p := &executionOnlyPlatform{execution: binding, permissions: tc.permissions, questions: tc.questions,
					compactTestPlatform: &compactTestPlatform{fakePlatform: &fakePlatform{PlatformID: platform, Caps: platforms.Capabilities{AutoApprove: true}}, rows: []db.Session{tc.row}}}
				p.ListPermissionsFn = func(id string) ([]platforms.LivePrompt, error) { return p.permissions, p.check(id) }
				p.ListQuestionsFn = func(id string) ([]platforms.LivePrompt, error) { return p.questions, p.check(id) }
				if isLocalAdapter(p) {
					reg.Register(cachedPromptsPlatform{p})
				} else {
					reg.Register(p)
				}
				if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'fake',0,1),(?,1,?,?,0,NULL)`, root, root, root, binding, platform); err != nil {
					t.Fatal(err)
				}
				// The toggle is stored for the execution; the default is off.
				for _, id := range []string{binding, "child"} {
					if err := s.stateDB.SetAutoApprove(ctx, platform, id, true); err != nil {
						t.Fatal(err)
					}
				}

				tag := "ocman:" + platform + ":" + root
				want := tag + ":" + tc.key
				rows, err := s.pushSnapshot(ctx)
				if err != nil || len(rows) != 1 || rows[0].Key != want ||
					!strings.HasPrefix(rows[0].Notification.Tag, tag+":") || !strings.HasPrefix(rows[0].Notification.URL, "/session/"+root+"?") {
					t.Fatalf("push snapshot = %+v, %v; want key %s", rows, err, want)
				}
				relevant, err := s.pushRelevant(ctx, map[string]bool{want: true})
				if err != nil || !relevant[want] {
					t.Fatalf("push relevance = %v, %v", relevant, err)
				}

				// The browser matches resolutions by the public conversation ID.
				entries, err := s.notificationEntries(ctx, 0, 500)
				if tc.row.Status == db.StatusDone {
					return // The browser asks for finished turns separately.
				}
				if err != nil || len(entries) != 1 || entries[0].ID != root {
					t.Fatalf("browser entries = %+v, %v", entries, err)
				}
				refs := entries[0].Permissions
				if tc.questions != nil {
					refs = entries[0].Questions
				}
				if refs == nil || len(*refs) != 1 || (*refs)[0].SessionID+":"+(*refs)[0].RequestID != tc.key {
					t.Fatalf("browser prompt identities = %+v, want %s", refs, tc.key)
				}

				// Auto-approve is still judging a local permission: nobody is alerted.
				if tc.permissions == nil || !isLocalAdapter(p) {
					return
				}
				prompt := tc.permissions[0]
				s.aaSvc().SetJudgeDelayMs(30_000)
				s.aaSvc().Ensure(platforms.ID(platform), p, prompt["sessionID"].(string), prompt["id"].(string), "bash", nil, nil)
				t.Cleanup(func() {
					s.aaSvc().Cancel(prompt["sessionID"].(string), prompt["id"].(string))
					s.aaSvc().Shutdown()
				})
				waitFor(t, func() bool {
					return s.aaSvc().DeferPermissionNotification(prompt["sessionID"].(string), prompt["id"].(string))
				})
				if rows, err := s.pushSnapshot(ctx); err != nil || len(rows) != 0 {
					t.Fatalf("judged permission pushed: %+v, %v", rows, err)
				}
				if entries, err := s.notificationEntries(ctx, 0, 500); err != nil || len(entries) != 0 {
					t.Fatalf("judged permission reached the browser: %+v, %v", entries, err)
				}
			})
		}
	}
}
