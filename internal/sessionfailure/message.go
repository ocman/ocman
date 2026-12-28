package sessionfailure

import "encoding/json"

// Unexplained is the message of a failure that names no readable reason.
const Unexplained = "The agent could not complete the turn."

// providerError is the error shape shared by failure events and stored
// assistant messages.
type providerError struct {
	Name    string `json:"name"`
	Message string `json:"message"`
	Data    struct {
		Message    string `json:"message"`
		StatusCode int    `json:"statusCode"`
	} `json:"data"`
}

func (e providerError) text() string {
	if text := clean(e.Data.Message); text != "" {
		return text
	}
	return clean(e.Message)
}

// Aborted reports an error name that means someone stopped the turn, which is
// not a failure.
func Aborted(name string) bool {
	return name == "MessageAbortedError" || name == "AbortError" || name == "aborted"
}

// FromMessage reads the redacted reason from a stored assistant message's data.
// It is empty when the message has no error, and Unexplained when the error has
// only a name.
func FromMessage(data []byte) (reason string, aborted bool) {
	var message struct {
		Error providerError `json:"error"`
	}
	// An unfamiliar error shape only loses the reason.
	_ = json.Unmarshal(data, &message)
	reason, aborted = message.Error.text(), Aborted(message.Error.Name)
	if reason == "" && message.Error.Name != "" && !aborted {
		reason = Unexplained
	}
	return reason, aborted
}
