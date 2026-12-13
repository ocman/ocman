package providerprotocol

import "github.com/ocman/ocman/internal/sessionusage"

const EventReportedUsage = "ocman.session.reported_usage"

type ReportedUsageEvent struct {
	SessionID string `json:"sessionID"`
	sessionusage.ReportedUsage
}
