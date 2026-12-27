package providerprotocol

const EventSessionNotice = "ocman.session.notice"

// LiveNoticesQuery opts into notices without a durable SSE id.
const LiveNoticesQuery = "notices"

// SettlementRetrySeverity marks the notice of a stuck turn. Only supervisors of
// earlier builds, which may outlive an upgrade, still send it.
const SettlementRetrySeverity = "settlement-retry"

type SessionNotice struct {
	SessionID   string `json:"sessionID"`
	Severity    string `json:"severity"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}
