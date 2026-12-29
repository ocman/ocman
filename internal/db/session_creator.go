package db

// SessionCreator is application launch provenance, not native ancestry.
// Platform includes the machine scope needed to identify the creator.
type SessionCreator struct {
	Platform  string `json:"platform"`
	SessionID string `json:"sessionId"`
	// Origin is the creator's origin, such as plugin. Plugin launches are
	// provenance only; clients do not nest or hide sessions under them.
	Origin    string `json:"origin,omitempty"`
	CreatedAt int64  `json:"createdAt"`
}
