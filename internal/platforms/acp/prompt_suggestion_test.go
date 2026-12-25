package acpexec

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/ocman/ocman/internal/promptsuggest"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestPromptSuggestionsCapabilityFollowsSetting(t *testing.T) {
	dir := t.TempDir()
	if err := promptsuggest.Write(dir, true); err != nil {
		t.Fatal(err)
	}
	// The fake agent rejects the handshake unless the capability matches its mode.
	for _, mode := range []string{"suggestions", "normal"} {
		opts := testOptions(t, mode)
		if mode == "suggestions" {
			opts.MCP.MCPTokenFile = filepath.Join(dir, "mcp-token")
		}
		c, err := Start(testContext(t), opts, Handlers{Update: func(context.Context, acp.SessionNotification) error { return nil }})
		if err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		_ = c.Close()
	}
}

func TestPublishPromptSuggestion(t *testing.T) {
	text := func(s string) string { return `{"prompt":[{"type":"text","text":"` + s + `"}]}` }
	link := `{"prompt":[{"type":"text","text":"see"},{"type":"resource_link","name":"a","uri":"file:///a"}]}`
	for _, tt := range []struct{ name, list, want string }{
		{"first is most likely", text("run the tests") + "," + text("commit"), "run the tests"},
		{"skips what cannot be typed", link + "," + text(" commit "), "commit"},
		{"skips blank and oversized", text("  ") + "," + text(strings.Repeat("a", providerprotocol.MaxPromptSuggestionBytes+1)), ""},
		{"empty list withdraws", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got []providerprotocol.PromptSuggestion
			w := &wire{callbacks: callbacks{handlers: Handlers{Update: func(_ context.Context, p acp.SessionNotification) error {
				return PublishPromptSuggestion(string(p.SessionId), p.Update.PromptSuggestionsUpdate, func(e providerprotocol.Event, _ func()) error {
					var s providerprotocol.PromptSuggestion
					err := json.Unmarshal(e.Properties, &s)
					got = append(got, s)
					return err
				})
			}}}}
			raw := `{"sessionId":"thread","update":{"sessionUpdate":"prompt_suggestions_update","suggestions":[` + tt.list + `]}}`
			if _, err := w.handle(t.Context(), acp.ClientMethodSessionUpdate, json.RawMessage(raw)); err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0] != (providerprotocol.PromptSuggestion{SessionID: "thread", Text: tt.want}) {
				t.Fatalf("published %+v, want %q", got, tt.want)
			}
		})
	}
	if err := PublishPromptSuggestion("", &acp.SessionPromptSuggestionsUpdate{}, nil); err != nil {
		t.Fatal(err)
	}
}
