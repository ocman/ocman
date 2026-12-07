package app

import (
	"testing"

	"github.com/ocman/ocman/internal/server"
)

func TestRequireOpenCodeV2(t *testing.T) {
	pin := func(major int, ok bool) {
		prev := installedOpenCodeMajor
		installedOpenCodeMajor = func() (int, bool) { return major, ok }
		t.Cleanup(func() { installedOpenCodeMajor = prev })
	}

	t.Run("v1 disables OpenCode only", func(t *testing.T) {
		pin(1, true)
		enabled := map[string]bool{"opencode": true, "claudecode": true}
		issue := requireOpenCodeV2(enabled)
		if issue == nil || issue.ID != server.IssueOpenCodeUnsupported {
			t.Fatalf("issue = %+v", issue)
		}
		if enabled["opencode"] || !enabled["claudecode"] {
			t.Fatalf("enabled = %v", enabled)
		}
	})

	t.Run("v2 keeps OpenCode", func(t *testing.T) {
		pin(2, true)
		enabled := map[string]bool{"opencode": true}
		if issue := requireOpenCodeV2(enabled); issue != nil || !enabled["opencode"] {
			t.Fatalf("issue = %+v, enabled = %v", issue, enabled)
		}
	})

	t.Run("disabled OpenCode is not checked", func(t *testing.T) {
		prev := installedOpenCodeMajor
		installedOpenCodeMajor = func() (int, bool) { t.Fatal("version read without OpenCode"); return 0, false }
		t.Cleanup(func() { installedOpenCodeMajor = prev })
		if issue := requireOpenCodeV2(map[string]bool{"claudecode": true}); issue != nil {
			t.Fatalf("issue = %+v", issue)
		}
	})
}
