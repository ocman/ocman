package conversationingest

import (
	"testing"
	"time"

	"github.com/ocman/ocman/internal/statev2"
)

func TestToolSweepDelay(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result statev2.RawHistorySweep
		want   time.Duration
	}{
		{"pending even without eligible tools", statev2.RawHistorySweep{Pending: true}, 15 * time.Second},
		{"writer queued after progress", statev2.RawHistorySweep{Pending: true, Yielded: true, Tools: 32}, time.Minute},
		{"pass finished", statev2.RawHistorySweep{Tools: 1}, 5 * time.Minute},
	} {
		if got := toolSweepDelay(tc.result); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
