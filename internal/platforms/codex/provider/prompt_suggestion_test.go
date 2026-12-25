package codexprovider

import (
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/ocman/ocman/internal/promptsuggest"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestPromptSuggestionsAreForwardedOnlyWhenEnabled(t *testing.T) {
	h, _ := acpHarness(t)
	createACP(t, h)
	path := promptsuggest.Path(t.TempDir())
	h.b.opts.MCP.PromptSuggestionsFile = path
	suggest := func(text string) {
		t.Helper()
		if err := h.b.acp.update(t.Context(), acp.SessionNotification{SessionId: "thr", Update: acp.SessionUpdate{
			PromptSuggestionsUpdate: &acp.SessionPromptSuggestionsUpdate{Suggestions: []acp.PromptSuggestion{{Prompt: []acp.ContentBlock{acp.TextBlock(text)}}}},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	suggest("while off")
	if err := promptsuggest.Write(path, true); err != nil {
		t.Fatal(err)
	}
	suggest("run the tests")
	// The first suggestion event is the one sent after the setting was turned on.
	if got := h.next(providerprotocol.EventPromptSuggestion, func(map[string]any) bool { return true }); got["text"] != "run the tests" {
		t.Fatalf("suggestion = %+v", got)
	}
}
