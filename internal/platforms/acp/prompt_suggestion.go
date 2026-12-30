package acpexec

import (
	"strings"

	acp "github.com/coder/acp-go-sdk"
	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/promptsuggest"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// PromptSuggestions reports whether the owner asked for suggested prompts.
func (m MCPConfig) PromptSuggestions() bool { return promptsuggest.Enabled(m.PromptSuggestionsFile) }

// PublishPromptSuggestion publishes the agent's most likely suggestion that is
// plain text, the only content the composer can prefill. No such suggestion
// withdraws the current one, as an empty ACP list does. A failed publish is only
// logged: returning it would fail the session's prompt over a hint.
func PublishPromptSuggestion(id string, update *acp.SessionPromptSuggestionsUpdate, publish func(providerprotocol.Event, func()) error) {
	if id == "" {
		return
	}
	text := ""
	for _, s := range update.Suggestions {
		if text = suggestionText(s.Prompt); text != "" {
			break
		}
	}
	if err := publish(providerprotocol.PromptSuggestion{SessionID: id, Text: text}.Event(), nil); err != nil {
		log.WithError(err).WithField("session_id", id).Warn("acp: publishing a suggested prompt")
	}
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
