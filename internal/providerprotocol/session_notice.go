package providerprotocol

const EventSessionNotice = "ocman.session.notice"

// LiveNoticesQuery opts into notices without a durable SSE id.
const LiveNoticesQuery = "notices"

type SessionNotice struct {
	SessionID   string `json:"sessionID"`
	Severity    string `json:"severity"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}
