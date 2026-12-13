package provider

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/sessionusage"
)

// observeReportedUsage is serialized by observeMu. Failed storage leaves the
// provider sequence untouched, so reconnect retries before it can ack idle.
func (a *Adapter) observeReportedUsage(seq uint64, event providerprotocol.Event, record func(context.Context, string, sessionusage.ReportedUsage) error) error {
	var p providerprotocol.ReportedUsageEvent
	if record != nil && json.Unmarshal(event.Properties, &p) == nil && p.SessionID != "" && p.Valid() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := record(ctx, p.SessionID, p.ReportedUsage); err != nil {
			return a.observationError(event.Type, p.SessionID, err)
		}
	}
	a.mu.Lock()
	a.seq = seq
	a.mu.Unlock()
	return nil
}
