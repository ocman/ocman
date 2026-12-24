package permissions

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/state"
)

// Claude approvals recorded before exact patterns hold raw tool arguments.
// The startup upgrade rewrites them as exact approvals, never globs; OpenCode approvals keep OpenCode's patterns; the upgrade runs once.
func TestLegacyClaudeApprovalsBecomeExact(t *testing.T) {
	st, err := state.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	record := func(platform, id string, patterns ...string) {
		if err := st.RecordApprovedPermission(t.Context(), platform, "parent", state.ApprovedPermission{PermissionID: id,
			PermissionText: "bash", Patterns: patterns, ApprovedBy: state.ApprovalActorUser, Reply: state.ApprovalReplyAlways}); err != nil {
			t.Fatal(err)
		}
	}
	for _, platform := range []string{"claudecode", "r-abc:claudecode", "opencode"} {
		record(platform, "p1", "echo *")
	}
	for range 2 {
		if err := st.EscapeLegacyApprovalPatterns(t.Context(), providerprotocol.ExactPattern); err != nil {
			t.Fatal(err)
		}
	}
	for platform, want := range map[string]string{"claudecode": `echo \*`, "r-abc:claudecode": `echo \*`, "opencode": "echo *"} {
		rows, err := st.ListApprovedPermissions(t.Context(), platform, "parent")
		if err != nil || len(rows) != 1 || !slices.Equal(rows[0].Patterns, []string{want}) {
			t.Fatalf("%s approvals %+v %v, want %q", platform, rows, err, want)
		}
	}
	// Rows recorded after the upgrade are already exact and stay as recorded.
	record("claudecode", "p2", providerprotocol.ExactPattern("ls ?"))
	if err := st.EscapeLegacyApprovalPatterns(t.Context(), providerprotocol.ExactPattern); err != nil {
		t.Fatal(err)
	}
	rows, err := st.ListApprovedPermissions(t.Context(), "claudecode", "parent")
	if err != nil || len(rows) != 2 || !slices.Equal(rows[1].Patterns, []string{`ls \?`}) {
		t.Fatalf("a current row was rewritten: %+v %v", rows, err)
	}
}
