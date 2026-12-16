package providersupervisor

import (
	"crypto/rand"
	"encoding/json"
	"time"

	"github.com/ocman/ocman/internal/providerprotocol"
)

// Persist the identity with the original event, before either the history
// observer or a live viewer sees it. A replay keeps the same identity.
func stampTurnFailure(event providerprotocol.Event) providerprotocol.Event {
	var props map[string]json.RawMessage
	if json.Unmarshal(event.Properties, &props) != nil || props == nil || len(props["eventID"]) != 0 {
		return event
	}
	props["eventID"], _ = json.Marshal("managed:" + rand.Text())
	props["occurredAt"], _ = json.Marshal(time.Now().UnixMilli())
	event.Properties, _ = json.Marshal(props)
	return event
}
