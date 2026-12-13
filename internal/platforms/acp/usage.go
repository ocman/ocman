package acpexec

import (
	"encoding/json"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/sessionusage"
)

// PublishUsage records an optional ACP snapshot in the supervisor's ordered spool.
func PublishUsage(id string, update *acp.SessionUsageUpdate, publish func(providerprotocol.Event, func()) error) error {
	usage := sessionusage.ReportedUsage{Used: int64(update.Used), Size: int64(update.Size), ObservedAt: time.Now().UnixNano()}
	if update.Cost != nil {
		cost := sessionusage.ReportedCost{Amount: update.Cost.Amount, Currency: strings.TrimSpace(update.Cost.Currency)}
		if cost.Valid() {
			usage.Cost = &cost
		}
	}
	if id == "" || !usage.Valid() {
		return nil
	}
	props, err := json.Marshal(providerprotocol.ReportedUsageEvent{SessionID: id, ReportedUsage: usage})
	if err != nil {
		return err
	}
	return publish(providerprotocol.Event{Type: providerprotocol.EventReportedUsage, Properties: props}, nil)
}
