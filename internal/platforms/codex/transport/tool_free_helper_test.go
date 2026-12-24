package codextransport

import (
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

// The CLI has no switch that removes every tool, so side questions stay
// unavailable. Read .agents/platforms.md before adding a helper here.
func TestToolFreeHelperIsNotOffered(t *testing.T) {
	if _, ok := any((*Platform)(nil)).(platforms.ToolFreeHelper); ok {
		t.Fatal("this platform can't guarantee a helper without tools")
	}
}
