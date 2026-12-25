package convevents

const TypePromptSuggested = "prompt.suggested"

// PromptSuggested is the prompt the agent predicts the user sends next. It is
// absolute: empty text withdraws it, and so does the next turn.
type PromptSuggested struct {
	Text string `json:"text"`
}

func (PromptSuggested) EventType() string      { return TypePromptSuggested }
func (PromptSuggested) durability() Durability { return Live }
func (e PromptSuggested) MarshalJSON() ([]byte, error) {
	type fields PromptSuggested
	return typed(e, fields(e))
}
