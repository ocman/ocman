package pluginsmod

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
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
		{"name only", plugins.ErrorSessionCapability, `{"role":"assistant","error":{"name":"APIError"}}`, "", &plugins.SessionCompleted{Error: "APIError"}},
		{"unknown shape", plugins.ErrorSessionCapability, `{"role":"assistant","error":true}`, "", &plugins.SessionCompleted{Error: "The session ended with an error."}},
		{"error status without details", plugins.ErrorSessionCapability, `{"role":"assistant"}`, "", &plugins.SessionCompleted{Error: "The session ended with an error."}},
		{"older plugin, no text", plugins.ManagedSessionCapability, failed, "", nil},
		{"older plugin, partial text", plugins.ManagedSessionCapability, failed, "Partial", &plugins.SessionCompleted{Text: "Partial"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			core := openStore(t)
			const pluginID = "org.example.results"
			d := plugins.Description{ID: pluginID, Name: "Results", Version: "1", Protocol: plugins.Version{Major: 1}, Scope: plugins.ScopeOwner, MaxConcurrency: 1,
				Capabilities:    []plugins.Capability{tt.capability},
				RequestedGrants: []string{plugins.SessionRunGrant},
				Settings:        []plugins.Setting{{Key: plugins.SessionProjectSetting, Label: "Project", Type: "string", Required: true}}}
			if err := core.DiscoverPlugin(t.Context(), d, "/unused/"+pluginID, strings.Repeat("a", 64), nil); err != nil {
				t.Fatal(err)
			}
			if err := core.SetPluginEnabled(t.Context(), pluginID, true, d.RequestedGrants); err != nil {
				t.Fatal(err)
			}
			detail := &platforms.SessionDetail{
				Session:  &db.Session{Status: db.StatusError},
				Messages: []db.Message{{ID: "answer", Data: json.RawMessage(tt.data)}},
			}
			if tt.text != "" {
				detail.Parts = []db.Part{{MessageID: "answer", Data: mustPartText(t, tt.text)}}
			}
			p := &followupPlatform{detail: detail}
			m := NewModule(Deps{Store: core, Adapter: func(context.Context, string, string) (platforms.Platform, bool) { return p, true }})
			if err := m.plugins.LinkPluginSession(t.Context(), "test", "session-a", pluginID); err != nil {
				t.Fatal(err)
			}
			var got []plugins.SessionCompleted
			m.sessionOnce.Do(func() {})
			m.sessionBroker = plugins.NewSessionBroker(
				func(_ context.Context, _ string, use func(plugins.Description, []string, plugins.Config) error) error {
					return use(d, []string{plugins.SessionRunGrant}, plugins.Config{})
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

// An error status belongs to the newest message, never to an earlier reply.
func TestFailedTurnIgnoresEarlierReply(t *testing.T) {
	detail := &platforms.SessionDetail{Session: &db.Session{Status: db.StatusError}, Messages: []db.Message{
		{ID: "answer", Data: json.RawMessage(`{"role":"assistant"}`)},
		{ID: "prompt", Data: json.RawMessage(`{"role":"user"}`)},
	}}
	if got := failedTurn(detail, "answer"); got != "" {
		t.Fatalf("earlier reply marked failed: %q", got)
	}
	detail.Messages = detail.Messages[:1]
	detail.Session.Status = db.StatusDone
	if got := failedTurn(detail, "answer"); got != "" {
		t.Fatalf("finished reply marked failed: %q", got)
	}
}
