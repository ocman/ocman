package acpbackend

import (
	"encoding/json"
	"strings"
	"testing"
)

// The snapshot budget is only sound if cost never underestimates encoding.
func TestMessageCostBoundsSettledEncoding(t *testing.T) {
	s := &session{id: fakeID}
	for _, text := range []string{"", "plain", "<>&\"\\\n\t\x01", "\u2028\u2029é漢🙂", "\xff\xfe broken", strings.Repeat("<\xff", 1000)} {
		raw, err := json.Marshal(text)
		if err != nil {
			t.Fatal(err)
		}
		if got := jsonStringSize(text); got < len(raw)-2 {
			t.Errorf("jsonStringSize(%q) = %d, encoding has %d", text, got, len(raw)-2)
		}
		live := messageView{id: "agy-live-" + fakeID + ":12", role: "assistant", text: text, thought: text, created: 1}
		cost := live.cost(s)
		settled := live
		settled.id, settled.model, settled.finish = "native-"+fakeID, "gemini-3-pro-preview", "end_turn"
		settled.completed = 1 << 52
		if size := encodedSize(settled.upserts(s)); cost < size {
			t.Errorf("cost %d underestimates settled encoding %d for %q", cost, size, text)
		}
	}
}
