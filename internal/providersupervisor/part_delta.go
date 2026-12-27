package providersupervisor

import (
	"encoding/json"
	"maps"
	"reflect"
	"strings"

	"github.com/ocman/ocman/internal/providerprotocol"
)

// StreamedPart returns a copy of a text or reasoning part to compare the
// part's next version with, nil for parts that do not stream text.
func StreamedPart(part map[string]any) map[string]any {
	if part["type"] != "text" && part["type"] != "reasoning" {
		return nil
	}
	return maps.Clone(part)
}

// PartDelta returns the message.part.delta that turns published, the version
// of a part readers already have, into next. It reports false when only the
// full part can: a new part, changed metadata such as a completion time, or
// text that did not simply grow. Comparing with the published version rather
// than with the last chunk means a chunk whose publish failed is included in
// the next delta.
func PartDelta(published, next map[string]any) (providerprotocol.Event, bool) {
	if published == nil || len(published) != len(next) {
		return providerprotocol.Event{}, false
	}
	for key, value := range next {
		if key != "text" && !reflect.DeepEqual(published[key], value) {
			return providerprotocol.Event{}, false
		}
	}
	before, _ := published["text"].(string)
	text, _ := next["text"].(string)
	delta, grew := strings.CutPrefix(text, before)
	if !grew || delta == "" {
		return providerprotocol.Event{}, false
	}
	data, err := json.Marshal(map[string]any{"sessionID": next["sessionID"], "messageID": next["messageID"],
		"partID": next["id"], "field": "text", "delta": delta})
	return providerprotocol.Event{Type: "message.part.delta", Properties: data}, err == nil
}
