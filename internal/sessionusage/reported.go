package sessionusage

import "math"

// ReportedCost is a cumulative session total in the agent's unit.
type ReportedCost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

func (c ReportedCost) Valid() bool {
	return c.Currency != "" && len(c.Currency) <= 64 && c.Amount >= 0 && !math.IsInf(c.Amount, 0)
}

// ReportedUsage is a context-window snapshot, not per-turn accounting.
type ReportedUsage struct {
	Used       int64         `json:"used"`
	Size       int64         `json:"size"`
	Cost       *ReportedCost `json:"cost,omitempty"`
	ObservedAt int64         `json:"observedAt"` // Unix nanoseconds, set by the observing supervisor
}

func (u ReportedUsage) Valid() bool {
	return u.Used >= 0 && u.Size > 0 && u.ObservedAt > 0 && (u.Cost == nil || u.Cost.Valid())
}
