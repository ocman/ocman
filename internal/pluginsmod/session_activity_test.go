package pluginsmod

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/convevents/v1map"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/sdk/plugin"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

func TestSessionActivityReachesOnlyPluginsThatDeclareIt(t *testing.T) {
	for _, tc := range []struct {
		capability plugins.Capability
		want       []string
	}{
		{plugins.ActivitySessionCapability, []string{"Let me look.", "bash|Run the tests|done"}},
		{plugins.ReasoningSessionCapability, []string{"Let me look."}},
	} {
		t.Run(fmt.Sprint(tc.capability.Version.Minor), func(t *testing.T) {
			const owner, session = "org.example.im", "session-a"
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			store := openStore(t)
			d := plugins.Description{ID: owner, Name: "IM", Version: "1", Protocol: plugins.Version{Major: 1}, Scope: plugins.ScopeOwner, MaxConcurrency: 1,
				Capabilities: []plugins.Capability{tc.capability}, RequestedGrants: []string{plugins.SessionRunGrant},
				Settings: []plugins.Setting{{Key: "project", Label: "Project", Type: "string", Required: true}}}
			if err := store.DiscoverPlugin(ctx, d, "/"+owner, strings.Repeat("a", 64), nil); err != nil {
				t.Fatal(err)
			}
			if err := store.SetPluginEnabled(ctx, owner, true, d.RequestedGrants); err != nil {
				t.Fatal(err)
			}
			p := &previewTestPlatform{fake: platformtest.Fake{ProxyEventsFn: func(_ context.Context, _ string, w io.Writer, flush func()) error {
				flush()
				tool := `{"type":"message.part.updated","properties":{"part":{"id":"t","messageID":"a","sessionID":"session-a","type":"tool","tool":"bash","state":{"status":"%s","title":"make secret","input":{"command":"make secret","description":"Run the tests"},"output":"secret"}}}}`
				for _, frame := range []string{
					`{"type":"message.updated","properties":{"info":{"id":"a","sessionID":"session-a","role":"assistant"}}}`,
					`{"type":"message.part.updated","properties":{"part":{"id":"p","messageID":"a","sessionID":"session-a","type":"text","text":"Let me look."}}}`,
					fmt.Sprintf(tool, "running"), fmt.Sprintf(tool, "completed"),
					`{"type":"session.idle","properties":{"sessionID":"session-a"}}`,
				} {
					if _, err := fmt.Fprintf(w, "data: %s\n\n", frame); err != nil {
						return err
					}
				}
				return nil
			}}}
			m := NewModule(Deps{Store: store, Adapter: func(context.Context, string, string) (platforms.Platform, bool) { return p, true }})
			m.Bind(ctx)
			if err := m.plugins.LinkPluginSession(ctx, "test", session, owner); err != nil {
				t.Fatal(err)
			}
			var got, turns []string
			handler := plugin.ActivitySessionHandler(func(context.Context, string, plugin.SessionCompleted) error { return nil },
				func(_ context.Context, p plugin.SessionPartial) error {
					got, turns = append(got, p.Text), append(turns, p.TurnID)
					return nil
				}, func(_ context.Context, a plugin.SessionActivity) error {
					got, turns = append(got, a.Tool+"|"+a.Title+"|"+a.State), append(turns, a.TurnID)
					return nil
				})
			m.sessionOnce.Do(func() {})
			m.sessionBroker = plugins.NewSessionBroker(store.WithPluginConversation, nil, func(ctx context.Context, _ string, call plugins.Call) (<-chan plugins.Reply, error) {
				if strings.Contains(string(call.Params), "secret") {
					t.Errorf("arguments or output sent: %s", call.Params)
				}
				value, err := handler(ctx, call, nil)
				replies := make(chan plugins.Reply, 1)
				replies <- plugins.Reply{Message: plugins.Envelope{Type: plugins.TypeResult, Result: &plugins.Result{Value: value}}, Err: err}
				return replies, nil
			})
			m.watchSessionPreview(ctx, owner, "test", session, nil, true)
			for ctx.Err() == nil { // the watch ends with the turn
				m.mu.Lock()
				left := len(m.sessionPreviews)
				m.mu.Unlock()
				if left == 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}
			m.workers.Close()
			if !slices.Equal(got, tc.want) || len(slices.Compact(turns)) != 1 {
				t.Fatalf("got %q in turns %q, want %q", got, turns, tc.want)
			}
		})
	}
}

func TestPreviewQueueKeepsOrderAndIsBounded(t *testing.T) {
	q := &previewQueue{}
	q.addText("a", "One")
	q.addTool(v1map.ToolCall{PartID: "t", Status: "running"})
	q.addText("b", "Two")
	q.addTool(v1map.ToolCall{PartID: "t", Status: "completed"})
	got := q.take()
	if len(got) != 2 || got[0].text != "Two" || got[1].tool == nil || got[1].tool.Status != "completed" || q.take() != nil {
		t.Fatalf("got %+v", got)
	}
	for i := range 2 * maxPreviewQueue {
		q.addTool(v1map.ToolCall{PartID: fmt.Sprint(i)})
	}
	if n := len(q.take()); n != maxPreviewQueue {
		t.Fatalf("queued %d", n)
	}
}

func TestSessionActivityIsAlwaysValid(t *testing.T) {
	for status, state := range map[string]string{"running": "running", "completed": "done", "error": "failed"} {
		a := sessionActivity("ses", "ses", v1map.ToolCall{MessageID: strings.Repeat("m", 500), PartID: "p", Tool: "bash", Description: "two\nlines " + strings.Repeat("é", 300), Status: status})
		if raw, _ := json.Marshal(a); a.Validate() != nil || a.State != state {
			t.Errorf("%s: %s", status, raw)
		}
	}
}

// A plugin only gets calls of the version agreed at launch, so an offer that
// lags behind the protocol silently disables everything newer.
func TestLaunchOffersTheLatestSessionVersion(t *testing.T) {
	d := plugins.Description{ID: "org.example.test", Name: "Test", Version: "1", Protocol: plugins.Version{Major: 1}, Scope: plugins.ScopeOwner, MaxConcurrency: 1,
		Capabilities: []plugins.Capability{plugins.LatestSessionCapability}, RequestedGrants: []string{plugins.SessionRunGrant},
		Settings: []plugins.Setting{{Key: plugins.SessionProjectSetting, Type: "string", Required: true, Label: "Project"}}}
	got, err := plugins.Negotiate(plugins.Version{Major: plugins.ProtocolMajor, Minor: plugins.ProtocolMinor}, supportedCapabilities(d, d.RequestedGrants), d)
	if err != nil || !slices.Equal(got.Capabilities, d.Capabilities) {
		t.Fatalf("agreed on %+v, %v", got, err)
	}
}
