package sessionhandoff

import (
	"encoding/json"

	"github.com/ocman/ocman/internal/db"
)

func isHistoryNotice(msg db.Message) bool {
	var data struct{ Role string }
	return json.Unmarshal(msg.Data, &data) == nil && data.Role == "notice"
}

func nativeHistoryCount(messages []db.Message) int {
	n := 0
	for _, msg := range messages {
		if !isHistoryNotice(msg) {
			n++
		}
	}
	return n
}

// Keep notices adjacent to the retained tail without spending a native slot.
func trimNativeHistory(messages []db.Message, keep int) []db.Message {
	if keep == 0 {
		return nil
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if !isHistoryNotice(messages[i]) {
			keep--
			if keep == 0 {
				return messages[i:]
			}
		}
	}
	return messages
}
