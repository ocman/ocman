package convevents

const TypeSessionNotice = "session.notice"

// SessionNotice is informational and is never part of conversation replay.
type SessionNotice struct {
	Severity    string `json:"severity"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

func (SessionNotice) EventType() string      { return TypeSessionNotice }
func (SessionNotice) durability() Durability { return Live }
func (n SessionNotice) MarshalJSON() ([]byte, error) {
	type fields SessionNotice
	return typed(n, fields(n))
}
