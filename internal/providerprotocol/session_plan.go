package providerprotocol

import "github.com/ocman/ocman/internal/sessionplan"

const EventSessionPlan = "ocman.session.plan"

type SessionPlanEvent struct {
	SessionID string `json:"sessionID"`
	sessionplan.Change
}
