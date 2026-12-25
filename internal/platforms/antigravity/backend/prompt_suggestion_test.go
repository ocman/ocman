package backend

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/ocman/ocman/internal/promptsuggest"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestPromptSuggestionsAreForwardedOnlyForOwnSessionWhenEnabled(t *testing.T) {
	b, s := testInteractionTurn(t)
	dir := t.TempDir()
	b.opts.MCP.MCPTokenFile = filepath.Join(dir, "mcp-token")
	suggest := func(session, text string) string {
		t.Helper()
		if err := b.update(s, acp.SessionNotification{SessionId: acp.SessionId(session), Update: acp.SessionUpdate{
			PromptSuggestionsUpdate: &acp.SessionPromptSuggestionsUpdate{Suggestions: []acp.PromptSuggestion{{Prompt: []acp.ContentBlock{acp.TextBlock(text)}}}},
		}}); err != nil {
			t.Fatal(err)
		}
		var snapshot providerprotocol.Snapshot
		call(t, b, http.MethodGet, "/sessions/"+fakeID+"/snapshot", "", 200, &snapshot)
		got := ""
		for _, e := range snapshot.Events {
			if e.Type == providerprotocol.EventPromptSuggestion {
				var p providerprotocol.PromptSuggestion
				if err := json.Unmarshal(e.Properties, &p); err != nil {
					t.Fatal(err)
				}
				got = p.Text
			}
		}
		return got
	}
	if got := suggest(fakeID, "while off"); got != "" {
		t.Fatalf("forwarded while off: %q", got)
	}
	if err := promptsuggest.Write(dir, true); err != nil {
		t.Fatal(err)
	}
	if got := suggest(foreignID, "foreign"); got != "" {
		t.Fatalf("forwarded another session's suggestion: %q", got)
	}
	if got := suggest(fakeID, "run the tests"); got != "run the tests" {
		t.Fatalf("suggestion = %q", got)
	}
}
