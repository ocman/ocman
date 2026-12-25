package acpexec

import (
	"strings"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/promptsuggest"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// PromptSuggestions reports whether the owner asked for suggested prompts.
func (m MCPConfig) PromptSuggestions() bool { return promptsuggest.Enabled(m.MCPTokenFile) }

// PublishPromptSuggestion publishes the agent's most likely suggestion that is
// plain text, the only content the composer can prefill. No such suggestion
// withdraws the current one, as an empty ACP list does.
func PublishPromptSuggestion(id string, update *acp.SessionPromptSuggestionsUpdate, publish func(providerprotocol.Event, func()) error) error {
	if id == "" {
		return nil
	}
	text := ""
	for _, s := range update.Suggestions {
		if text = suggestionText(s.Prompt); text != "" {
			break
		}
	}
	return publish(providerprotocol.PromptSuggestion{SessionID: id, Text: text}.Event(), nil)
}

func suggestionText(blocks []acp.ContentBlock) string {
	var parts []string
	for _, b := range blocks {
		if b.Text == nil {
			return ""
		}
		parts = append(parts, b.Text.Text)
	}
	text := strings.TrimSpace(strings.Join(parts, "\n"))
	if len(text) > providerprotocol.MaxPromptSuggestionBytes {
		return ""
	}
	return text
}
