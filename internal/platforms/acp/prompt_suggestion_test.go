package acpexec

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/ocman/ocman/internal/promptsuggest"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestPromptSuggestionsCapabilityFollowsSetting(t *testing.T) {
	path := promptsuggest.Path(t.TempDir())
	if err := promptsuggest.Write(path, true); err != nil {
		t.Fatal(err)
	}
	// The fake agent rejects the handshake unless the capability matches its mode.
	for _, mode := range []string{"suggestions", "normal"} {
		opts := testOptions(t, mode)
		if mode == "suggestions" {
			opts.MCP.PromptSuggestionsFile = path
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
				PublishPromptSuggestion(string(p.SessionId), p.Update.PromptSuggestionsUpdate, func(e providerprotocol.Event, _ func()) error {
					var s providerprotocol.PromptSuggestion
					err := json.Unmarshal(e.Properties, &s)
					got = append(got, s)
					return err
				})
				return nil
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
	PublishPromptSuggestion("", &acp.SessionPromptSuggestionsUpdate{}, nil)
	// A hint that cannot be saved must not fail the session's prompt.
	PublishPromptSuggestion("thread", &acp.SessionPromptSuggestionsUpdate{}, func(providerprotocol.Event, func()) error { return errors.New("event refused") })
}

func TestSuggestionSettingReachesSupervisorsWithoutMCP(t *testing.T) {
	dir := t.TempDir()
	if err := promptsuggest.Write(promptsuggest.Path(dir), true); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"", "127.0.0.1:42"} {
		var m MCPConfig
		fs := flag.NewFlagSet("", flag.ContinueOnError)
		m.BindFlags(fs, "codex")
		if err := fs.Parse(OwnerArgs(addr, dir)); err != nil {
			t.Fatal(err)
		}
		if !m.PromptSuggestions() || m.MCPAddr != addr || (m.MCPTokenFile == "") != (addr == "") {
			t.Fatalf("addr %q: %+v", addr, m)
		}
	}
}
