package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/autoapprove"
	"github.com/ocman/ocman/internal/convevents"
	"github.com/ocman/ocman/internal/convevents/v1map"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// pluginReplyServer answers the plugin's reply with respond.
func pluginReplyServer(t *testing.T, respond func() error) (*Server, *fakePlatform) {
	t.Helper()
	srv, reg := newSessionsTestServer(t)
	srv.autoapproveMod.set(srv.newAutoapproveModule(autoapprove.Deps{
		DefaultEnabled: true, Store: srv.stateDB, SessionDir: func(string) (string, error) { return "/repo", nil },
	}))
	if err := srv.stateDB.SetJudgeDelayMs(t.Context(), 30_000); err != nil {
		t.Fatal(err)
	}
	srv.aaSvc().SetJudgeDelayMs(30_000)
	adapter := &fakePlatform{PlatformID: "opencode", SessionList: []db.Session{{ID: "ses", Platform: "opencode", Directory: "/repo"}},
		RespondPermissionFn: func(platforms.RespondPermissionRequest) error { return respond() }}
	reg.Register(adapter)
	reg.RememberSessions("opencode", adapter.SessionList)
	return srv, adapter
}

func pluginReply(ctx context.Context, srv *Server, reply string) error {
	return srv.sessions.RespondPermission(ctx, "opencode", platforms.RespondPermissionRequest{
		SessionID: "ses", PermissionID: "per", Reply: reply, ByPlugin: true,
		Prompt: platforms.LivePrompt{"id": "per", "sessionID": "ses", "permission": "bash", "patterns": []any{"git push"}},
	})
}

type streamRecorder struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *streamRecorder) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

// firstResolution maps the stream as conversation clients see it.
func (s *streamRecorder) firstResolution() *convevents.PromptResolved {
	s.mu.Lock()
	defer s.mu.Unlock()
	mapper := v1map.New(v1map.Options{SessionID: "ses", Now: func() int64 { return 1 }})
	for _, block := range strings.Split(s.b.String(), "\n\n") {
		for _, ev := range mapper.Map(v1map.ParseFrame([]byte(block))).Events {
			if resolved, ok := ev.(convevents.PromptResolved); ok {
				return &resolved
			}
		}
	}
	return nil
}

// Conversation clients keep the first resolution they see, and the agent can
// publish the reply before ocman knows whether it accepted the plugin's.
func TestStreamCreditsTheConfirmedActorFirst(t *testing.T) {
	plugin, user, external := convevents.ByPlugin, convevents.ByUser, convevents.ByExternal
	for _, tc := range []struct {
		name, reply, event string
		late               bool // the event arrives after the reply returned
		err                error
		want               string
	}{
		{name: "approved", reply: "once", event: "once", want: plugin},
		{name: "rejected", reply: "reject", event: "reject", want: plugin},
		{name: "rejected, event later", reply: "reject", event: "reject", late: true, want: plugin},
		{name: "user was first", reply: "once", event: "once", err: platforms.ErrNotFound, want: user},
		{name: "user answered differently", reply: "reject", event: "once", want: user},
		{name: "unknown outcome", reply: "reject", event: "reject", err: errors.New("connection reset"), want: external},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sending, observed := make(chan struct{}), make(chan struct{})
			srv, adapter := pluginReplyServer(t, func() error {
				close(sending)
				if !tc.late {
					<-observed
				}
				return tc.err
			})
			returned := make(chan struct{})
			adapter.ProxyEventsFn = func(ctx context.Context, _ string, w io.Writer, _ func()) error {
				<-sending
				if tc.late {
					<-returned
				}
				_, err := fmt.Fprintf(w, "id: 7\ndata: {\"type\":\"permission.replied\",\"properties\":{\"sessionID\":\"ses\",\"requestID\":\"per\",\"reply\":%q}}\n\n", tc.event)
				close(observed)
				<-ctx.Done()
				return err
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var out streamRecorder
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = srv.proxyConversationSource(ctx, "ses", adapter, &out, &out, func() {})
			}()
			if err := pluginReply(t.Context(), srv, tc.reply); !errors.Is(err, tc.err) {
				t.Fatalf("respond: %v", err)
			}
			close(returned)
			waitFor(t, func() bool { return out.firstResolution() != nil })
			if got := out.firstResolution(); got.By != tc.want || got.Outcome != tc.event {
				t.Errorf("first resolution %+v, want %s by %s", got, tc.event, tc.want)
			}
			cancel()
			<-done
		})
	}
}

// A live prompt list can show a prompt before the watcher has seen it asked.
func TestPluginReplyBeforeTheAskIsObservedIsAudited(t *testing.T) {
	srv, adapter := pluginReplyServer(t, func() error { return nil })
	if err := pluginReply(t.Context(), srv, "once"); err != nil {
		t.Fatal(err)
	}
	srv.aaSvc().Ensure("opencode", adapter, "ses", "per", "bash", []string{"git push"}, nil)
	srv.aaSvc().HandlePermissionReplied(t.Context(), "ses", "per", "once")
	time.Sleep(50 * time.Millisecond) // let a wrong late capture overwrite it
	row, ok, err := srv.stateDB.ApprovedPermission(t.Context(), "opencode", "ses", "per")
	if err != nil || !ok || row.ApprovedBy != "plugin" || row.PermissionText != "bash" || len(row.Patterns) != 1 {
		t.Fatalf("recorded %+v (%v), %v", row, ok, err)
	}
	stats, err := srv.stateDB.PermissionApprovalStats(t.Context(), 0, "")
	if err != nil || stats.EligibleRequests != 1 || stats.UserDecisionCount != 0 || stats.UnresolvedEligibleRequests != 0 {
		t.Fatalf("stats %+v, %v", stats, err)
	}
}

// The prompt is still pending, so observing it again must evaluate it again.
func TestFailedPluginReplyLeavesThePromptEligible(t *testing.T) {
	var srv *Server
	srv, adapter := pluginReplyServer(t, func() error {
		// The cancelled judge releases its claim while the reply is out.
		waitFor(t, func() bool { return !srv.aaSvc().DeferPermissionNotification("ses", "per") })
		return errors.New("connection refused")
	})
	ensure := func() { srv.aaSvc().Ensure("opencode", adapter, "ses", "per", "bash", []string{"git push"}, nil) }
	ensure()
	if !srv.aaSvc().DeferPermissionNotification("ses", "per") {
		t.Fatal("no judge before the reply")
	}
	if err := pluginReply(t.Context(), srv, "once"); err == nil {
		t.Fatal("reply succeeded")
	}
	ensure()
	if !srv.aaSvc().DeferPermissionNotification("ses", "per") {
		t.Fatal("the pending prompt is never evaluated again")
	}
	srv.aaSvc().Cancel("ses", "per")
}
