package claudeprovider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/autoapprove"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/sessionsvc"
	"github.com/ocman/ocman/internal/state"
)

// oneAdapter is the session service's registry for one adapter, leaving
// the harness's lifecycle sink in place.
// providerPlatform presents the socket adapter where application code takes a
// Platform; persisted reads are not exercised by these protocol tests.
type providerPlatform struct {
	*provider.Adapter
	platformtest.NoBrowsing
}

type oneAdapter struct{ a platforms.Platform }

func (oneAdapter) CanonicalSessionIDs() bool { return false }

func (r oneAdapter) Get(id platforms.ID) (platforms.Platform, bool) { return r.a, id == r.a.ID() }
func (r oneAdapter) Platforms() []platforms.Platform                { return []platforms.Platform{r.a} }
func (r oneAdapter) PlatformForSession(context.Context, string) (platforms.Platform, bool) {
	return r.a, true
}

func setRecordRetry(t *testing.T, d time.Duration) {
	old := recordRetry.Swap(int64(d))
	t.Cleanup(func() { recordRetry.Store(old) })
}

// replyHooks records the session service's success hooks, wired as the
// server wires them: a successful reply is the user's decision.
type replyHooks struct {
	mu      sync.Mutex
	replies []string
}

func (r *replyHooks) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.replies...)
}

const askMake = `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"make *"},"tool_use_id":"t1"}}}
{"direction":"stdin","message":{"type":"control_response","response":{"subtype":"success","request_id":"r1"}}}
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false,"result":"done"}}
`

// A second reply that conflicts with the decision claude already received is
// refused through the session service: no success hook runs for it, and the
// rules and recorded provenance follow the decision claude actually received.
func TestConflictingReplyIsRefused(t *testing.T) {
	for _, c := range []struct{ first, conflicting string }{{"always", "reject"}, {"reject", "always"}, {"once", "always"}} {
		t.Run(c.first, func(t *testing.T) {
			st, err := state.Open(filepath.Join(t.TempDir(), "state.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = st.Close() })
			aa := autoapprove.NewService(autoapprove.Deps{Store: st})
			h, got := promptHarness(t, writeFixture(t, askMake), func(h *liveHarness, e providerprotocol.Event) {
				aa.HandleProviderEvent(t.Context(), providerPlatform{Adapter: h.adapter}, e)
			})
			registry := oneAdapter{providerPlatform{Adapter: h.adapter}}
			hooks := &replyHooks{}
			svc := sessionsvc.New(registry, sessionsvc.Hooks{PermissionReplySucceeded: func(ctx context.Context, _ platforms.ID, req platforms.RespondPermissionRequest) {
				hooks.mu.Lock()
				hooks.replies = append(hooks.replies, req.Reply)
				hooks.mu.Unlock()
				aa.HandleDirectPermissionReply(ctx, req.SessionID, req.PermissionID, req.Reply)
			}})
			id := h.create(t)
			h.send(t, id, "go")
			var p []platforms.LivePrompt
			waitFor(t, "prompt", func() bool { p, _ = h.adapter.ListPermissions(t.Context(), id); return len(p) == 1 })
			reply := func(r string) error {
				return svc.RespondPermission(t.Context(), string(PlatformID), platforms.RespondPermissionRequest{SessionID: id, PermissionID: p[0]["id"].(string), Reply: r})
			}
			if err := reply(c.first); err != nil {
				t.Fatal(err)
			}
			if err := reply(c.conflicting); err == nil {
				t.Fatal("a second, conflicting decision was accepted")
			}
			waitFor(t, "turn idle", func() bool { _, _, n := h.events.get(id); return n == 1 })
			waitFor(t, "reply recorded", func() bool { return len(got.props("permission.replied")) > 0 })
			if r := got.props("permission.replied"); len(r) != 1 || r[0]["reply"] != c.first {
				t.Fatalf("recorded %+v, want %s", r, c.first)
			}
			if hooks := hooks.got(); len(hooks) != 1 || hooks[0] != c.first {
				t.Fatalf("success hooks = %v, want [%s]", hooks, c.first)
			}
			if n := strings.Count(stdinLog(t), `"control_response"`); n != 1 {
				t.Fatalf("claude received %d decisions, want 1", n)
			}
			// Rules: only an effective "always" grants (exactly) make *.
			rules, err := os.ReadFile(filepath.Join(h.dir, "rules.json"))
			if err != nil && !errors.Is(err, os.ErrNotExist) { // absent until a rule is granted
				t.Fatal(err)
			}
			if granted := strings.Contains(string(rules), `"approved":{"`+id); granted != (c.first == "always") {
				t.Fatalf("rules after %s/%s = %s", c.first, c.conflicting, rules)
			}
			if c.first != "always" && strings.Contains(string(rules), "make") {
				t.Fatalf("an undelivered always left a rule: %s", rules)
			}
			var approved []state.ApprovedPermission
			waitFor(t, "provenance", func() bool {
				approved, _ = st.ListApprovedPermissions(t.Context(), PlatformID, id)
				return c.first == "reject" || len(approved) == 1
			})
			time.Sleep(50 * time.Millisecond)
			approved, _ = st.ListApprovedPermissions(t.Context(), PlatformID, id)
			switch {
			case c.first == "reject" && len(approved) != 0:
				t.Fatalf("a rejected call was recorded as approved: %+v", approved)
			case c.first != "reject" && (len(approved) != 1 || string(approved[0].Reply) != c.first || approved[0].ApprovedBy != state.ApprovalActorUser):
				t.Fatalf("provenance = %+v, want user %s", approved, c.first)
			}
		})
	}
}

// An answer claude received can still be refused as an event when it exceeds
// the event size limit. It is reported as unrecorded, not as recorded: the
// question stays listed, a different answer or a dismissal is refused, claude
// gets no second decision, and the turn still settles.
func TestUnrecordableAnswerIsNotRedelivered(t *testing.T) {
	setRecordRetry(t, time.Hour)
	h, got := promptHarness(t, writeFixture(t, `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"control_request","request_id":"q1","request":{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[{"question":"Which?","header":"H","options":[{"label":"A"},{"label":"B"}],"multiSelect":false}]},"tool_use_id":"t1"}}}
{"direction":"stdin","message":{"type":"control_response","response":{"subtype":"success","request_id":"q1"}}}
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false,"result":"done"}}
`), nil)
	registry := oneAdapter{providerPlatform{Adapter: h.adapter}}
	svc := sessionsvc.New(registry, sessionsvc.Hooks{})
	id := h.create(t)
	h.send(t, id, "go")
	var q []platforms.LivePrompt
	waitFor(t, "question", func() bool { q, _ = h.adapter.ListQuestions(t.Context(), id); return len(q) == 1 })
	qid := q[0]["id"].(string)
	answer := func(a string) error {
		return svc.RespondQuestion(t.Context(), string(PlatformID), platforms.RespondQuestionRequest{SessionID: id, RequestID: qid, Answers: [][]string{{a}}})
	}
	oversized := strings.Repeat("A", providerprotocol.MaxEventBytes)
	if err := answer(oversized); !errors.Is(err, platforms.ErrReplyUnrecorded) {
		t.Fatalf("unrecordable answer = %v, want it reported as unrecorded", err)
	}
	if err := answer("B"); !errors.Is(err, platforms.ErrUpstreamRejected) {
		t.Fatalf("different answer = %v, want refused", err)
	}
	if err := svc.RejectQuestion(t.Context(), string(PlatformID), platforms.RejectQuestionRequest{SessionID: id, RequestID: qid}); !errors.Is(err, platforms.ErrUpstreamRejected) {
		t.Fatalf("dismissal = %v, want refused", err)
	}
	waitFor(t, "turn idle", func() bool { _, _, n := h.events.get(id); return n == 1 })
	if len(got.props("question.replied"))+len(got.props("question.rejected")) != 0 || len(h.live.pendingPrompts(id, true)) != 1 {
		t.Fatal("the unrecorded question was resolved")
	}
	if n := strings.Count(stdinLog(t), `"control_response"`); n != 1 {
		t.Fatalf("claude received %d decisions, want 1", n)
	}
}
