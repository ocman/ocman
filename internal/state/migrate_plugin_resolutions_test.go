package state

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
)

func TestPluginResolutionMigrationKeepsLifecyclesAndIndexes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrateTo(raw, 143); err != nil {
		t.Fatal(err)
	}
	before := schemaObjects(t, raw, true)
	if _, err := raw.Exec(`INSERT INTO permission_lifecycle
		(platform, session_id, permission_id, directory, project_root, requested_at, resolved_at, resolution, manually_preempted)
		VALUES ('opencode', 's', 'old', '/repo/sub', '/repo', 10, 20, 'user-once', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if after := schemaObjects(t, d.db, true); !slices.Equal(before, after) {
		t.Fatalf("schema objects changed:\n%v\n%v", before, after)
	}
	for id, resolution := range map[string]PermissionResolution{"once": PermissionResolutionPluginOnce, "reject": PermissionResolutionPluginRejected} {
		if err := d.UpsertPermissionLifecycle(t.Context(), PermissionLifecycle{Platform: "opencode", SessionID: "s", PermissionID: id,
			Directory: "/repo", RequestedAt: 30, ResolvedAt: 40, Resolution: resolution}); err != nil {
			t.Fatal(err)
		}
	}
	stats, err := d.PermissionApprovalStats(t.Context(), 0, "/repo")
	if err != nil {
		t.Fatal(err)
	}
	// Plugin answers are resolved, but nobody decided or approved them for the user.
	if stats.EligibleRequests != 3 || stats.UserDecisionCount != 1 || stats.UserDenied != 0 || stats.AutoApprovedCount != 0 ||
		stats.ManualPreemptions != 1 || stats.UnresolvedEligibleRequests != 0 {
		t.Fatalf("stats %+v", stats)
	}
}
