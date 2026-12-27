package db

import (
	"encoding/json"
	"fmt"

	ocv2 "github.com/ocman/ocman/internal/platforms/opencode/apiv2"
)

func convertV2HistoryMessage(sessionID, id, kind string, raw json.RawMessage) (ocv2.V1Message, bool, error) {
	var native map[string]any
	if kind == "" || json.Unmarshal(raw, &native) != nil || native == nil {
		return ocv2.V1Message{}, false, fmt.Errorf("OpenCode message %s has no valid raw body", id)
	}
	native["id"], native["type"] = id, kind
	converted, ok := ocv2.ConvertMessage(sessionID, native)
	return converted, ok, nil
}
