package sidebar

import (
	"strings"
	"testing"
	"time"
)

// The idle sweep repeats this statement every minute for every retained session,
// so it may not join display state that the sweep never reads.
func TestCleanupInventoryReadsOnlyWhatTheSweepNeeds(t *testing.T) {
	r, _, _ := sidebarInventory(t, 1000)
	args := make([]any, strings.Count(selectCleanupInventory, "?"))
	for i := range args {
		args[i] = ""
	}
	copy(args, []any{`[{"Owner":"owner","Platform":"test","Source":"source","Generation":"g"}]`, "[]", time.Now().UnixMilli(), "owner"})
	plan := strings.Join(queryPlan(t, r, selectCleanupInventory, args), "\n")
	if !strings.Contains(plan, "SEARCH entry USING INDEX sqlite_autoindex_session_catalog_1 (id=?)") {
		t.Errorf("inventory walks the catalogue instead of looking sessions up:\n%s", plan)
	}
	for _, unused := range []string{"halted", "SEARCH a ", "SEARCH ap ", "SEARCH v ", "SEARCH pin ", "SEARCH b ", "SEARCH att ", "SEARCH lm ", "SEARCH bgc ", "SEARCH pc ", "ORDER BY"} {
		if strings.Contains(plan, unused) {
			t.Errorf("inventory reads %q, which the idle sweep does not use:\n%s", unused, plan)
		}
	}
}
