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

func TestFactoryActionFooterKeepsEarlierLinkAndFollowingProse(t *testing.T) {
	const earlier = "Read the original notice.\n\n[Open Factory actions](/factory/epics/earlier)\n\nKeep these details."
	if got, stripped := stripFactoryActionFooter(earlier); stripped || got != earlier {
		t.Fatalf("historical content changed: %q, stripped %v", got, stripped)
	}
	withFooter := earlier + "\n\n[Open Factory actions](/factory/epics/final)"
	if got, stripped := stripFactoryActionFooter(withFooter); !stripped || got != earlier {
		t.Fatalf("stripped content = %q, stripped %v", got, stripped)
	}
}
