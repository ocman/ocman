package inbox

import (
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/state"
)

func TestHistoricalFactoryActionView(t *testing.T) {
	m := NewModule(Deps{})
	item := state.InboxItem{
		ID: "factory-action-epic", Category: state.InboxFactory,
		Body: "Review the plan.\n\n[Open Factory actions](/factory/epics/epic)",
	}
	for source, note := range map[string]string{
		"local":  "Historical Factory action.",
		"laptop": "If the owning machine still runs the built-in Factory",
	} {
		got := m.itemView(source, item, nil)
		if !strings.HasPrefix(got.Body, "Review the plan.\n\n"+note) || strings.Contains(got.Body, "/factory/epics") {
			t.Errorf("%s view = %q", source, got.Body)
		}
	}
	item.ID = "message"
	if got := m.itemView("local", item, nil); got.Body != item.Body {
		t.Fatalf("non-action message changed: %q", got.Body)
	}
}
