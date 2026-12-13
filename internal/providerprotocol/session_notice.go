package providerprotocol

const EventSessionNotice = "ocman.session.notice"

type SessionNotice struct {
	SessionID   string `json:"sessionID"`
	Severity    string `json:"severity"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}
