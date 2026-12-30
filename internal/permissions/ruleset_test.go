package permissions

import (
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

// Allows is the session-rules sweep on a glob platform: rules allow every
// pattern of the prompt.
func Allows(rules []platforms.PermissionRule, permission string, patterns []string) bool {
	return RuleSet{Matcher: GlobMatch, Configured: rules}.Allows(permission, patterns)
}

func TestRuleSetAllowsGlob(t *testing.T) {
	yolo := []platforms.PermissionRule{{Permission: "*", Pattern: "*", Action: "allow"}}
	autoEdit := []platforms.PermissionRule{
		{Permission: "edit", Pattern: "*", Action: "allow"},
		{Permission: "bash", Pattern: "*", Action: "ask"},
	}
	tests := []struct {
		name       string
		rules      []platforms.PermissionRule
		permission string
		patterns   []string
		want       bool
	}{
		{"no rules asks", nil, "bash", []string{"ls"}, false},
		{"yolo allows bash", yolo, "bash", []string{"rm -rf build", "ls"}, true},
		{"yolo allows no patterns", yolo, "webfetch", nil, true},
		{"auto-edit allows edit", autoEdit, "edit", []string{"src/a.go"}, true},
		{"auto-edit asks bash", autoEdit, "bash", []string{"ls"}, false},
		{"last match wins", append(append([]platforms.PermissionRule{}, yolo...), platforms.PermissionRule{Permission: "bash", Pattern: "*", Action: "deny"}), "bash", []string{"ls"}, false},
		{"later yolo overrides deny", append([]platforms.PermissionRule{{Permission: "bash", Pattern: "*", Action: "deny"}}, yolo...), "bash", []string{"ls"}, true},
		{"every pattern must allow", []platforms.PermissionRule{{Permission: "bash", Pattern: "git *", Action: "allow"}}, "bash", []string{"git status", "rm x"}, false},
		{"trailing space-star matches bare command", []platforms.PermissionRule{{Permission: "bash", Pattern: "git *", Action: "allow"}}, "bash", []string{"git"}, true},
		{"question mark is one char", []platforms.PermissionRule{{Permission: "read", Pattern: "a?.txt", Action: "allow"}}, "read", []string{"ab.txt"}, true},
		{"regex chars are literal", []platforms.PermissionRule{{Permission: "read", Pattern: "a.(b)", Action: "allow"}}, "read", []string{"axxb"}, false},
		{"backslashes compare as slashes", []platforms.PermissionRule{{Permission: "read", Pattern: `C:\src\*`, Action: "allow"}}, "read", []string{"C:/src/a"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Allows(tt.rules, tt.permission, tt.patterns); got != tt.want {
				t.Fatalf("Allows = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDeniesTool(t *testing.T) {
	rule := func(permission, pattern, action string) platforms.PermissionRule {
		return platforms.PermissionRule{Permission: permission, Pattern: pattern, Action: action}
	}
	for name, tc := range map[string]struct {
		rules []platforms.PermissionRule
		want  bool
	}{
		"no rules":            {nil, false},
		"other tool":          {[]platforms.PermissionRule{rule("mcp__ocman__inbox", "*", "deny")}, false},
		"first name":          {[]platforms.PermissionRule{rule("mcp__ocman__notes", "*", "deny")}, true},
		"second name":         {[]platforms.PermissionRule{rule("ocman_notes", "*", "deny")}, true},
		"everything but this": {[]platforms.PermissionRule{rule("*", "*", "deny"), rule("ocman_*", "*", "allow")}, false},
		"later deny":          {[]platforms.PermissionRule{rule("ocman_notes", "*", "allow"), rule("mcp__ocman__*", "*", "deny")}, true},
		"ask is no denial":    {[]platforms.PermissionRule{rule("*", "*", "deny"), rule("ocman_notes", "*", "ask")}, false},
		"some arguments only": {[]platforms.PermissionRule{rule("ocman_notes", "delete", "deny")}, false},
	} {
		if got := (RuleSet{Matcher: ExactMatch, Configured: tc.rules}).DeniesTool("mcp__ocman__notes", "ocman_notes"); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
