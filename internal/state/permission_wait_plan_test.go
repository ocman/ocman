package state

import (
	"fmt"
	"strings"
	"testing"
)

// The platform-scoped wait read must seek both growth tables through their
// (platform, time) indexes instead of scanning every retained row.
func TestAgentUserWaitsPlanSeeksPlatformIndexes(t *testing.T) {
	d := openTestStateDB(t)
	for _, platform := range []string{"opencode", "claudecode"} {
		for i := range 20 {
			row := PermissionLifecycle{Platform: platform, SessionID: fmt.Sprintf("s%d", i),
				PermissionID: "p", Directory: "/repo", RequestedAt: int64(1000 + i),
				Resolution: PermissionResolutionUserOnce, ResolvedAt: int64(2000 + i)}
			if err := d.UpsertPermissionLifecycle(t.Context(), row); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := d.StartAgentUserWait(t.Context(), "opencode", "s", "question", "q", 1000); err != nil {
		t.Fatal(err)
	}
	if err := d.ResolveAgentUserWait(t.Context(), "opencode", "s", "question", "q", 2000); err != nil {
		t.Fatal(err)
	}
	plan := stateQueryPlan(t, d.db, agentUserWaitsSQL, 5000, "opencode", 5000, 1, 5000, "opencode", 5000, 1)
	t.Log(plan)
	for _, want := range []string{
		"USING INDEX permission_lifecycle_platform_idx",
		"USING INDEX agent_user_wait_platform_idx",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("missing %s:\n%s", want, plan)
		}
	}
	for _, table := range []string{"permission_lifecycle", "agent_user_wait"} {
		if strings.Contains(plan, "SCAN "+table) {
			t.Errorf("plan scans %s:\n%s", table, plan)
		}
	}
}
