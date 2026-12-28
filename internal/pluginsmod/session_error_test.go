package pluginsmod

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionfailure"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

// A provider failure ends the turn. The owning plugin must learn that, with
// the reason, even when the session produced no text at all.
func TestFailedSessionTurnReachesPlugin(t *testing.T) {
	const failed = `{"role":"assistant","error":{"name":"APIError","data":{"message":"Your workspace is out of credits."}}}`
	for _, tt := range []struct {
		name       string
		capability plugins.Capability
		data, text string
		want       *plugins.SessionCompleted
	}{
		{"no text", plugins.ErrorSessionCapability, failed, "", &plugins.SessionCompleted{Error: "Your workspace is out of credits."}},
		{"partial text", plugins.ErrorSessionCapability, failed, "Partial", &plugins.SessionCompleted{Text: "Partial", Error: "Your workspace is out of credits."}},
		{"name only", plugins.ErrorSessionCapability, `{"role":"assistant","error":{"name":"APIError"}}`, "", &plugins.SessionCompleted{Error: "The agent could not complete the turn."}},
		{"unknown shape", plugins.ErrorSessionCapability, `{"role":"assistant","error":true}`, "", &plugins.SessionCompleted{Error: "The agent could not complete the turn."}},
		{"error status without details", plugins.ErrorSessionCapability, `{"role":"assistant"}`, "", &plugins.SessionCompleted{Error: "The agent could not complete the turn."}},
		{"secret in the reason", plugins.ErrorSessionCapability, `{"role":"assistant","error":{"data":{"message":"Rejected sk-abcdefghijklmnop"}}}`, "", &plugins.SessionCompleted{Error: "Rejected [redacted]"}},
		{"blank partial text", plugins.ErrorSessionCapability, failed, " \n", &plugins.SessionCompleted{Error: "Your workspace is out of credits."}},
		{"invalid partial text", plugins.ErrorSessionCapability, failed, "a\x00b", &plugins.SessionCompleted{Error: "Your workspace is out of credits."}},
		{"aborted", plugins.ErrorSessionCapability, `{"role":"assistant","error":{"name":"MessageAbortedError","data":{"message":"Interrupted"}}}`, "", nil},
		{"aborted with text", plugins.ErrorSessionCapability, `{"role":"assistant","error":{"name":"AbortError"}}`, "Partial", &plugins.SessionCompleted{Text: "Partial"}},
		{"older plugin, no text", plugins.ManagedSessionCapability, failed, "", nil},
		{"older plugin, partial text", plugins.ManagedSessionCapability, failed, "Partial", &plugins.SessionCompleted{Text: "Partial"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			detail := &platforms.SessionDetail{
				Session:  &db.Session{Status: db.StatusError},
				Messages: []db.Message{{ID: "answer", Data: json.RawMessage(tt.data)}},
			}
			if tt.text != "" {
				detail.Parts = []db.Part{{MessageID: "answer", Data: mustPartText(t, tt.text)}}
			}
			m := failedModule(t, tt.capability, Deps{Adapter: detailAdapter(detail)})
			var got []plugins.SessionCompleted
			m.sessionOnce.Do(func() {})
			m.sessionBroker = plugins.NewSessionBroker(
				func(_ context.Context, _ string, use func(plugins.Description, []string, plugins.Config) error) error {
					return use(plugins.Description{Capabilities: []plugins.Capability{tt.capability}}, []string{plugins.SessionRunGrant}, plugins.Config{})
				}, nil, func(_ context.Context, _ string, call plugins.Call) (<-chan plugins.Reply, error) {
					var c plugins.SessionCompleted
					if err := json.Unmarshal(call.Params, &c); err != nil {
						return nil, err
					}
					got = append(got, c)
					replies := make(chan plugins.Reply, 1)
					replies <- plugins.Reply{Message: plugins.Envelope{Type: plugins.TypeResult, Result: &plugins.Result{Value: json.RawMessage(`{}`)}}}
					return replies, nil
				})
			m.replyToSession(t.Context(), "test", "session-a")
			m.replyToSession(t.Context(), "test", "session-a") // a repeated edge adds nothing
			rows, err := m.plugins.ClaimPluginSessionCompletions(t.Context(), 10)
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range rows {
				m.deliverSessionCompletion(t.Context(), row)
			}
			if tt.want == nil {
				if len(got) != 0 {
					t.Fatalf("unexpected completions: %+v", got)
				}
				return
			}
			if len(got) != 1 || got[0].Text != tt.want.Text || got[0].Error != tt.want.Error {
				t.Fatalf("completions = %+v, want %+v", got, *tt.want)
			}
		})
	}
}

// failedModule links one session to an enabled plugin of the given session minor.
func failedModule(t *testing.T, capability plugins.Capability, deps Deps) *Module {
	t.Helper()
	const pluginID = "org.example.results"
	deps.Store = openStore(t)
	d := plugins.Description{ID: pluginID, Name: "Results", Version: "1", Protocol: plugins.Version{Major: 1}, Scope: plugins.ScopeOwner, MaxConcurrency: 1,
		Capabilities:    []plugins.Capability{capability},
		RequestedGrants: []string{plugins.SessionRunGrant},
		Settings:        []plugins.Setting{{Key: plugins.SessionProjectSetting, Label: "Project", Type: "string", Required: true}}}
	if err := deps.Store.DiscoverPlugin(t.Context(), d, "/unused/"+pluginID, strings.Repeat("a", 64), nil); err != nil {
		t.Fatal(err)
	}
	if err := deps.Store.SetPluginEnabled(t.Context(), pluginID, true, d.RequestedGrants); err != nil {
		t.Fatal(err)
	}
	m := NewModule(deps)
	if err := m.plugins.LinkPluginSession(t.Context(), "test", "session-a", pluginID); err != nil {
		t.Fatal(err)
	}
	return m
}

func detailAdapter(detail *platforms.SessionDetail) func(context.Context, string, string) (platforms.Platform, bool) {
	return func(context.Context, string, string) (platforms.Platform, bool) {
		return &followupPlatform{detail: detail}, true
	}
}

func recordedTurns(t *testing.T, m *Module) []string {
	t.Helper()
	rows, err := m.plugins.db.QueryContext(t.Context(), `SELECT operation_id||'|'||text||'|'||error FROM plugin_session_outbox ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	turns := []string{}
	for rows.Next() {
		var turn string
		if err := rows.Scan(&turn); err != nil {
			t.Fatal(err)
		}
		turns = append(turns, turn)
	}
	return turns
}

func wantTurns(t *testing.T, m *Module, want ...string) {
	t.Helper()
	if got := recordedTurns(t, m); !slices.Equal(got, want) {
		t.Fatalf("recorded turns = %q, want %q", got, want)
	}
}

const outOfCredits = `{"role":"assistant","error":{"name":"APIError","data":{"message":"out of credits"}}}`

// A quota failure ocman continues on the next model is not the turn's outcome:
// nothing is reported and the run keeps its tools until the hold ends.
func TestContinuedTurnIsNotReported(t *testing.T) {
	for _, text := range []string{"", "Partial"} {
		detail := &platforms.SessionDetail{Session: &db.Session{Status: db.StatusError}, Messages: []db.Message{{ID: "m1", Data: json.RawMessage(outOfCredits)}}}
		if text != "" {
			detail.Parts = []db.Part{{MessageID: "m1", Data: mustPartText(t, text)}}
		}
		continues := true
		m := failedModule(t, plugins.ErrorSessionCapability, Deps{Adapter: detailAdapter(detail),
			Continuation: func(_ context.Context, platform, session string, message db.Message) (bool, bool) {
				if platform != "test" || session != "session-a" || message.ID != "m1" || string(message.Data) != outOfCredits {
					t.Fatalf("asked about %s %s %+v", platform, session, message)
				}
				return continues, true
			}})
		b := &sessionToolBinding{plugin: "org.example.results", platform: "test", session: "session-a", token: "token", cancel: func() {}, done: make(chan struct{})}
		m.sessionTools.Store(b.token, b)
		if !m.replyToSession(t.Context(), "test", "session-a") {
			t.Fatal("a held turn is not checked again")
		}
		wantTurns(t, m)
		if _, ok := m.sessionTools.Load(b.token); !ok {
			t.Fatal("a continued run lost its tools")
		}
		continues = false
		if m.replyToSession(t.Context(), "test", "session-a") {
			t.Fatal("a final failure is still pending")
		}
		wantTurns(t, m, "session-a:m1|"+text+"|out of credits")
		if _, ok := m.sessionTools.Load(b.token); ok {
			t.Fatal("a failed run kept its tools")
		}
	}
}

// OpenCode can fail before it writes any assistant message. The failure is then
// stored beside the transcript and belongs to the unanswered prompt.
func TestFailureBeforeAnyReplyReachesPlugin(t *testing.T) {
	now := time.Now().UnixMilli()
	detail := &platforms.SessionDetail{Session: &db.Session{Status: db.StatusDone}, Messages: []db.Message{
		{ID: "m1", TimeCreated: now - 60_000, Data: json.RawMessage(`{"role":"assistant","finish":"stop"}`)},
		{ID: "p2", TimeCreated: now - 40_000, Data: json.RawMessage(`{"role":"user"}`)},
	}, Parts: []db.Part{{MessageID: "m1", Data: mustPartText(t, "first")}}}
	var failures []sessionfailure.Failure
	m := failedModule(t, plugins.ErrorSessionCapability, Deps{Adapter: detailAdapter(detail),
		TurnFailures: func(_ context.Context, platform, session string, after int64) ([]sessionfailure.Failure, error) {
			if platform != "test" || session != "session-a" || after != now-40_000 {
				t.Fatalf("asked for %s %s %d", platform, session, after)
			}
			return failures, nil
		}})
	if !m.replyToSession(t.Context(), "test", "session-a") {
		t.Fatal("an unanswered prompt is not checked again")
	}
	wantTurns(t, m, "session-a:m1|first|")
	// The assistant message may still be on its way.
	failures = []sessionfailure.Failure{{Message: "model not found", OccurredAt: time.Now().UnixMilli()}}
	if !m.replyToSession(t.Context(), "test", "session-a") {
		t.Fatal("a fresh failure did not wait for its message")
	}
	wantTurns(t, m, "session-a:m1|first|")
	failures[0].OccurredAt = now - 30_000
	if m.replyToSession(t.Context(), "test", "session-a") {
		t.Fatal("a recorded failure is still pending")
	}
	wantTurns(t, m, "session-a:m1|first|", "session-a:p2||model not found")
}

// A stored message without a reason takes the one recorded beside it.
func TestFailureUsesRecordedReason(t *testing.T) {
	detail := &platforms.SessionDetail{Session: &db.Session{Status: db.StatusError}, Messages: []db.Message{
		{ID: "m1", TimeCreated: time.Now().UnixMilli(), Data: json.RawMessage(`{"role":"assistant"}`)}}}
	m := failedModule(t, plugins.ErrorSessionCapability, Deps{Adapter: detailAdapter(detail),
		TurnFailures: func(context.Context, string, string, int64) ([]sessionfailure.Failure, error) {
			return []sessionfailure.Failure{{Message: "earlier"}, {Message: "out of credits"}}, nil
		}})
	m.replyToSession(t.Context(), "test", "session-a")
	wantTurns(t, m, "session-a:m1||out of credits")
}

// The first full sweep after a plugin moves to 1.11 finds every textless
// failure the older version never received. Those runs ended long ago.
func TestOldTextlessFailureIsNotReplayed(t *testing.T) {
	old := time.Now().Add(-recentSessionWindow - time.Hour).UnixMilli()
	message := db.Message{ID: "m1", TimeCreated: old, Data: json.RawMessage(outOfCredits)}
	detail := &platforms.SessionDetail{Session: &db.Session{Status: db.StatusError}, Messages: []db.Message{message}}
	m := failedModule(t, plugins.ErrorSessionCapability, Deps{Adapter: detailAdapter(detail)})
	m.ReconcileSessionCompletions(t.Context())
	wantTurns(t, m)
	detail.Messages[0].TimeCreated = 0
	detail.Session.TimeUpdated = old
	m.replyToSession(t.Context(), "test", "session-a")
	wantTurns(t, m)
	detail.Session.TimeUpdated = time.Now().UnixMilli()
	m.replyToSession(t.Context(), "test", "session-a")
	wantTurns(t, m, "session-a:m1||out of credits")
}

// A textless failure recorded for 1.11 cannot be sent to an older version. It
// must not dead-letter and block the session's later turns.
func TestDowngradedPluginSkipsTextlessFailure(t *testing.T) {
	detail := &platforms.SessionDetail{Session: &db.Session{Status: db.StatusError}, Messages: []db.Message{{ID: "m1", Data: json.RawMessage(outOfCredits)}}}
	m := failedModule(t, plugins.ManagedSessionCapability, Deps{Adapter: detailAdapter(detail)})
	const pluginID = "org.example.results"
	for _, turn := range []sessionTurn{{failure: "out of credits"}, {text: "second"}} {
		if _, err := m.plugins.appendSessionTurn(t.Context(), pluginID, "test", "session-a", "session-a:"+turn.text, turn); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := m.plugins.ClaimPluginSessionCompletions(t.Context(), 10)
	if err != nil || len(rows) != 1 || rows[0].Text != "" {
		t.Fatalf("head = %+v %v", rows, err)
	}
	if !m.deliverSessionCompletion(t.Context(), rows[0]) {
		t.Fatal("undeliverable failure did not settle")
	}
	rows, err = m.plugins.ClaimPluginSessionCompletions(t.Context(), 10)
	if err != nil || len(rows) != 1 || rows[0].Text != "second" {
		t.Fatalf("later turn stayed blocked: %+v %v", rows, err)
	}
}

// A plugin may ask the session to try again after a failed turn, whether or not
// the turn wrote text or even an assistant message.
func TestSessionFollowupAfterFailedTurn(t *testing.T) {
	for name, ended := range map[string]string{"failed message": "answer-b", "unanswered prompt": "prompt-b"} {
		t.Run(name, func(t *testing.T) {
			m, p, _, sent := followupFixture(t)
			p.detail.Session.Status = db.StatusError
			if ended == "prompt-b" {
				p.detail.Session.Status = db.StatusDone
				p.detail.Messages = append(p.detail.Messages, db.Message{ID: ended, TimeCreated: 2, Data: json.RawMessage(`{"role":"user"}`)})
			} else {
				p.detail.Messages = append(p.detail.Messages, db.Message{ID: ended, TimeCreated: 2, Data: json.RawMessage(outOfCredits)})
			}
			row, err := m.plugins.appendSessionTurn(t.Context(), "plugin-a", "test", "session-a", "session-a:"+ended, sessionTurn{failure: "out of credits"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := m.sendSession(t.Context(), "plugin-a", plugins.SessionSendParams{After: sessionOutboxOperation(row), Prompt: "Try again"}, "retry"); err != nil || len(*sent) != 1 {
				t.Fatalf("follow-up after a failure: sent=%d err=%v", len(*sent), err)
			}
		})
	}
}

// ocman aborted this turn to switch models and the switch failed. A person's
// abort looks the same in the transcript but is not a failure.
func TestFailedModelSwitchIsReported(t *testing.T) {
	const aborted = `{"role":"assistant","error":{"name":"MessageAbortedError","data":{"message":"Aborted"}}}`
	for _, text := range []string{"", "Partial"} {
		detail := &platforms.SessionDetail{Session: &db.Session{Status: db.StatusError}, Messages: []db.Message{{ID: "m1", Data: json.RawMessage(aborted)}}}
		if text != "" {
			detail.Parts = []db.Part{{MessageID: "m1", Data: mustPartText(t, text)}}
		}
		m := failedModule(t, plugins.ErrorSessionCapability, Deps{Adapter: detailAdapter(detail),
			Continuation: func(context.Context, string, string, db.Message) (bool, bool) { return false, true }})
		m.replyToSession(t.Context(), "test", "session-a")
		wantTurns(t, m, "session-a:m1|"+text+"|"+quotaFailure)
	}
}

// The next model took the prompt and failed before replying. The earlier
// partial text must not arrive as a successful reply.
func TestFailedContinuationDoesNotReportPartialReply(t *testing.T) {
	now := time.Now().UnixMilli()
	for _, tt := range []struct {
		name    string
		failure []sessionfailure.Failure
		behind  bool
		want    []string
		reply   string
	}{
		{"settling", []sessionfailure.Failure{{Message: "model not found", OccurredAt: now}}, true, nil, ""},
		{"failed", []sessionfailure.Failure{{Message: "model not found", OccurredAt: now - 30_000}}, false, []string{"session-a:p2||model not found"}, ""},
		{"no failure recorded", nil, true, []string{"session-a:m1|Partial|out of credits"}, ""},
		{"error with only a name", nil, true, []string{"session-a:m1|Partial|The agent could not complete the turn."}, `{"role":"assistant","error":{"name":"APIError"}}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			detail := &platforms.SessionDetail{Session: &db.Session{Status: db.StatusDone}, Messages: []db.Message{
				{ID: "m1", TimeCreated: now - 60_000, Data: json.RawMessage(cmp.Or(tt.reply, outOfCredits))},
				{ID: "p2", TimeCreated: now - 40_000, Data: json.RawMessage(`{"role":"user"}`)},
			}, Parts: []db.Part{{MessageID: "m1", Data: mustPartText(t, "Partial")}}}
			m := failedModule(t, plugins.ErrorSessionCapability, Deps{Adapter: detailAdapter(detail),
				TurnFailures: func(context.Context, string, string, int64) ([]sessionfailure.Failure, error) { return tt.failure, nil }})
			if behind := m.replyToSession(t.Context(), "test", "session-a"); behind != tt.behind {
				t.Fatalf("behind = %v, want %v", behind, tt.behind)
			}
			wantTurns(t, m, tt.want...)
		})
	}
}

// A paused plugin is owed its failures too, however long the pause lasts.
func TestFailureIsRecordedWhilePluginIsDisabled(t *testing.T) {
	detail := &platforms.SessionDetail{Session: &db.Session{Status: db.StatusError}, Messages: []db.Message{{ID: "m1", Data: json.RawMessage(outOfCredits)}}}
	m := failedModule(t, plugins.ErrorSessionCapability, Deps{Adapter: detailAdapter(detail)})
	if err := m.store.SetPluginEnabled(t.Context(), "org.example.results", false, nil); err != nil {
		t.Fatal(err)
	}
	m.replyToSession(t.Context(), "test", "session-a")
	wantTurns(t, m, "session-a:m1||out of credits")
}

// A failed prompt's receipt supersedes the reply before it, so pruning may
// delete that reply's receipt. Reconciliation must not deliver the reply again,
// also while a further prompt is waiting for its answer.
func TestPrunedReplyBeforeFailedPromptIsNotRepeated(t *testing.T) {
	now := time.Now().UnixMilli()
	detail := &platforms.SessionDetail{Session: &db.Session{Status: db.StatusDone}, Messages: []db.Message{
		{ID: "m1", TimeCreated: now - 60_000, Data: json.RawMessage(`{"role":"assistant","finish":"stop"}`)},
		{ID: "p2", TimeCreated: now - 40_000, Data: json.RawMessage(`{"role":"user"}`)},
	}, Parts: []db.Part{{MessageID: "m1", Data: mustPartText(t, "first")}}}
	failures := []sessionfailure.Failure{{Message: "model not found", OccurredAt: now - 30_000}}
	m := failedModule(t, plugins.ErrorSessionCapability, Deps{Adapter: detailAdapter(detail),
		TurnFailures: func(context.Context, string, string, int64) ([]sessionfailure.Failure, error) { return failures, nil }})
	m.ReconcileSessionCompletions(t.Context())
	wantTurns(t, m, "session-a:m1|first|", "session-a:p2||model not found")
	if _, err := m.plugins.db.ExecContext(t.Context(), `UPDATE plugin_session_outbox SET status='done',updated_at=1`); err != nil {
		t.Fatal(err)
	}
	if err := m.plugins.PrunePluginSessionOutbox(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantTurns(t, m, "session-a:p2||model not found")
	m.ReconcileSessionCompletions(t.Context())
	wantTurns(t, m, "session-a:p2||model not found")
	failures = nil
	detail.Messages = append(detail.Messages, db.Message{ID: "p3", TimeCreated: now, Data: json.RawMessage(`{"role":"user"}`)})
	m.ReconcileSessionCompletions(t.Context())
	wantTurns(t, m, "session-a:p2||model not found")
}

// A long turn that has just failed is news, however long ago it started.
func TestLongFailedTurnIsReported(t *testing.T) {
	now := time.Now()
	data := fmt.Sprintf(`{"role":"assistant","time":{"completed":%d},"error":{"data":{"message":"out of credits"}}}`, now.UnixMilli())
	detail := &platforms.SessionDetail{Session: &db.Session{Status: db.StatusError}, Messages: []db.Message{
		{ID: "m1", TimeCreated: now.Add(-recentSessionWindow - time.Hour).UnixMilli(), Data: json.RawMessage(data)}}}
	m := failedModule(t, plugins.ErrorSessionCapability, Deps{Adapter: detailAdapter(detail)})
	m.replyToSession(t.Context(), "test", "session-a")
	wantTurns(t, m, "session-a:m1||out of credits")
}
