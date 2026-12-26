package server

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/autoapprove"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// A plugin's reply is never recorded as the user's, whichever of the adapter's
// return and the agent's own reply event comes first, and also when it cancels
// a judge that was about to decide.
func TestPluginPermissionReplyIsNotAttributedToTheUser(t *testing.T) {
	user, plugin := state.ApprovalActorUser, state.ApprovalActorPlugin
	for _, tc := range []struct {
		name          string
		byPlugin      bool
		reply         string
		during, after string // reply event observed while and after sending
		err           error
		wantBy        state.ApprovalActor // empty means no recorded approval
		// Statistics must not count a plugin's answer as a user decision.
		wantUserDecisions, wantUnresolved int
	}{
		{name: "event after", byPlugin: true, reply: "once", after: "once", wantBy: plugin},
		{name: "event first", byPlugin: true, reply: "once", during: "once", wantBy: plugin},
		{name: "event twice", byPlugin: true, reply: "once", during: "once", after: "once", wantBy: plugin},
		{name: "no event", byPlugin: true, reply: "once", wantBy: plugin},
		{name: "delivered but unrecorded", byPlugin: true, reply: "once", after: "once", err: platforms.ErrReplyUnrecorded, wantBy: plugin},
		{name: "reject", byPlugin: true, reply: "reject", during: "reject", after: "reject"},
		{name: "user won with the same reply", byPlugin: true, reply: "once", during: "once", err: fmt.Errorf("gone: %w", platforms.ErrNotFound), wantBy: user, wantUserDecisions: 1},
		{name: "user won with another reply", byPlugin: true, reply: "reject", during: "always", wantBy: user, wantUserDecisions: 1},
		{name: "user answers after a failure", byPlugin: true, reply: "reject", after: "once", err: errors.New("connection reset"), wantBy: user, wantUserDecisions: 1},
		{name: "ambiguous", byPlugin: true, reply: "once", during: "once", err: errors.New("connection reset"), wantUnresolved: 1},
		{name: "user reply", reply: "once", after: "once", wantBy: user, wantUserDecisions: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, reg := newSessionsTestServer(t)
			srv.autoapproveMod.set(srv.newAutoapproveModule(autoapprove.Deps{
				DefaultEnabled: true, Store: srv.stateDB, SessionDir: func(string) (string, error) { return "/repo", nil },
			}))
			stats := func() state.PermissionApprovalStats {
				got, err := srv.stateDB.PermissionApprovalStats(t.Context(), 0, "")
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			observe := func(reply string) {
				if reply != "" {
					srv.aaSvc().HandlePermissionReplied(t.Context(), "ses", "per", reply)
				}
			}
			adapter := &fakePlatform{PlatformID: "opencode", SessionList: []db.Session{{ID: "ses", Platform: "opencode", Directory: "/repo"}}}
			adapter.RespondPermissionFn = func(platforms.RespondPermissionRequest) error {
				// The cancelled judge has time to release its claim here.
				waitFor(t, func() bool { return !srv.aaSvc().DeferPermissionNotification("ses", "per") })
				observe(tc.during)
				return tc.err
			}
			reg.Register(adapter)
			reg.RememberSessions("opencode", adapter.SessionList)
			if err := srv.stateDB.SetAutoApprove(t.Context(), "opencode", "ses", true); err != nil {
				t.Fatal(err)
			}
			if err := srv.stateDB.SetJudgeDelayMs(t.Context(), 30_000); err != nil {
				t.Fatal(err)
			}
			srv.aaSvc().SetJudgeDelayMs(30_000)
			srv.aaSvc().Ensure("opencode", adapter, "ses", "per", "bash", []string{"git push"}, nil)
			waitFor(t, func() bool { return stats().EligibleRequests == 1 })

			err := srv.sessions.RespondPermission(t.Context(), "opencode", platforms.RespondPermissionRequest{
				SessionID: "ses", PermissionID: "per", Reply: tc.reply, ByPlugin: tc.byPlugin})
			if !errors.Is(err, tc.err) {
				t.Fatalf("respond: %v, want %v", err, tc.err)
			}
			observe(tc.after)

			if tc.wantBy != "" {
				waitFor(t, func() bool {
					_, ok, err := srv.stateDB.ApprovedPermission(t.Context(), "opencode", "ses", "per")
					return err == nil && ok
				})
			}
			// Leave a wrong late capture time to overwrite the right one.
			time.Sleep(50 * time.Millisecond)
			row, ok, err := srv.stateDB.ApprovedPermission(t.Context(), "opencode", "ses", "per")
			if err != nil || ok != (tc.wantBy != "") || row.ApprovedBy != tc.wantBy {
				t.Fatalf("recorded %+v (%v), %v; want by %q", row, ok, err, tc.wantBy)
			}
			// Statistics are written in the background, unlike the audit row.
			waitFor(t, func() bool { return stats().UnresolvedEligibleRequests == tc.wantUnresolved })
			got := stats()
			if got.UserDecisionCount != tc.wantUserDecisions || got.UnresolvedEligibleRequests != tc.wantUnresolved || got.AutoApprovedCount != 0 {
				t.Fatalf("stats %+v; want %d user decisions, %d unresolved", got, tc.wantUserDecisions, tc.wantUnresolved)
			}
		})
	}
}
