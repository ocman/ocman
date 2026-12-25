package providerprotocol

import "encoding/json"

// EventPromptSuggestion carries the prompt the agent predicts the user sends
// next. It is absolute: empty text withdraws the current suggestion.
const EventPromptSuggestion = "ocman.session.prompt_suggestion"

// MaxPromptSuggestionBytes bounds text shown as a composer hint.
const MaxPromptSuggestionBytes = 4096

type PromptSuggestion struct {
	SessionID string `json:"sessionID"`
	Text      string `json:"text"`
}

func (p PromptSuggestion) Event() Event {
	props, _ := json.Marshal(p)
	return Event{Type: EventPromptSuggestion, Properties: props}
}
