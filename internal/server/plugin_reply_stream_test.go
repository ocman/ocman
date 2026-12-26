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
	"github.com/ocman/ocman/internal/state"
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

// streamRecorder is a subscriber. It reads nothing until gate closes, if set.
type streamRecorder struct {
	gate <-chan struct{}
	mu   sync.Mutex
	b    strings.Builder
}

func (s *streamRecorder) Write(p []byte) (int, error) {
	if s.gate != nil {
		<-s.gate
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *streamRecorder) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// firstResolution maps the stream as conversation clients see it.
func (s *streamRecorder) firstResolution() *convevents.PromptResolved {
	mapper := v1map.New(v1map.Options{SessionID: "ses", Now: func() int64 { return 1 }})
	for _, block := range strings.Split(s.text(), "\n\n") {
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

// startReplyStream streams the agent's reply event to out once the plugin's
// reply is being sent, and closes the returned channel after handing it over.
func startReplyStream(t *testing.T, srv *Server, adapter *fakePlatform, out io.Writer, event string, sending <-chan struct{}) <-chan struct{} {
	t.Helper()
	observed := make(chan struct{})
	adapter.ProxyEventsFn = func(ctx context.Context, _ string, w io.Writer, _ func()) error {
		select {
		case <-sending:
		case <-ctx.Done(): // the test failed before it replied
			return ctx.Err()
		}
		_, err := io.WriteString(w, "data: "+event+"\n\n")
		close(observed)
		<-ctx.Done()
		return err
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.proxyConversationSource(ctx, "ses", adapter, out, out, func() {})
	}()
	t.Cleanup(func() { cancel(); <-done })
	return observed
}

// A cancellation is nobody's answer, so it is not held for the plugin's reply.
func TestStreamForwardsACancellationDuringAPluginReply(t *testing.T) {
	const event = `{"type":"permission.replied","properties":{"sessionID":"ses","requestID":"per","reply":"reject","reason":"cancelled"}}`
	var out streamRecorder
	var before *convevents.PromptResolved
	sending := make(chan struct{})
	var observed <-chan struct{}
	srv, adapter := pluginReplyServer(t, func() error {
		close(sending)
		<-observed
		before = out.firstResolution()
		return platforms.ErrNotFound
	})
	observed = startReplyStream(t, srv, adapter, &out, event, sending)
	if err := pluginReply(t.Context(), srv, "reject"); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("respond: %v", err)
	}
	if before == nil || before.Outcome != convevents.ResolvedCancelled || before.By != convevents.ByUser {
		t.Errorf("resolution before the reply settled %+v, want a cancellation", before)
	}
	waitFor(t, func() bool { return out.firstResolution() != nil })
	if !strings.Contains(out.text(), event) {
		t.Errorf("cancellation was rewritten: %s", out.text())
	}
}

// Attribution only adds to the agent's event.
func TestStreamKeepsTheReplyEventsOtherFields(t *testing.T) {
	var out streamRecorder
	sending := make(chan struct{})
	var observed <-chan struct{}
	srv, adapter := pluginReplyServer(t, func() error { close(sending); <-observed; return nil })
	observed = startReplyStream(t, srv, adapter, &out,
		`{"id":"evt_1","type":"permission.replied","properties":{"sessionID":"ses","requestID":"per","reply":"once","callID":"call_1"}}`, sending)
	if err := pluginReply(t.Context(), srv, "once"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return strings.Contains(out.text(), "permission.replied") })
	for _, want := range []string{`"id":"evt_1"`, `"callID":"call_1"`, `"by":"plugin"`} {
		if !strings.Contains(out.text(), want) {
			t.Errorf("missing %s in %s", want, out.text())
		}
	}
}

// A viewer that stopped reading must not cost the plugin its audit record.
func TestStalledSubscriberDoesNotDelayThePluginReply(t *testing.T) {
	gate := make(chan struct{})
	out := streamRecorder{gate: gate}
	sending := make(chan struct{})
	var observed <-chan struct{}
	srv, adapter := pluginReplyServer(t, func() error { close(sending); <-observed; return nil })
	observed = startReplyStream(t, srv, adapter, &out,
		`{"type":"permission.replied","properties":{"sessionID":"ses","requestID":"per","reply":"once"}}`, sending)
	resume := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(resume)
	replied := make(chan error, 1)
	go func() { replied <- pluginReply(t.Context(), srv, "once") }()
	select {
	case err := <-replied:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Error("the plugin's reply waits for the subscriber")
	}
	row, ok, err := srv.stateDB.ApprovedPermission(t.Context(), "opencode", "ses", "per")
	if err != nil || !ok || row.ApprovedBy != "plugin" {
		t.Errorf("recorded %+v (%v), %v", row, ok, err)
	}
	resume()
	waitFor(t, func() bool { return out.firstResolution() != nil })
	if got := out.firstResolution(); got.By != convevents.ByPlugin || got.Outcome != "once" {
		t.Errorf("first resolution %+v, want once by plugin", got)
	}
}

// A live prompt list can show a prompt before the watcher has seen it asked.
func TestPluginReplyBeforeTheAskIsObservedIsAudited(t *testing.T) {
	srv, adapter := pluginReplyServer(t, func() error { return nil })
	if err := pluginReply(t.Context(), srv, "once"); err != nil {
		t.Fatal(err)
	}
	srv.aaSvc().Ensure("opencode", adapter, "ses", "per", "bash", []string{"git push"}, nil)
	row, ok, err := srv.stateDB.ApprovedPermission(t.Context(), "opencode", "ses", "per")
	if err != nil || !ok || row.ApprovedBy != "plugin" || row.PermissionText != "bash" || len(row.Patterns) != 1 {
		t.Fatalf("recorded %+v (%v), %v", row, ok, err)
	}
	// Statistics are written in the background, unlike the audit row.
	var stats state.PermissionApprovalStats
	waitFor(t, func() bool {
		stats, err = srv.stateDB.PermissionApprovalStats(t.Context(), 0, "")
		return err != nil || stats.EligibleRequests == 1 && stats.UnresolvedEligibleRequests == 0
	})
	if err != nil || stats.UserDecisionCount != 0 {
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
