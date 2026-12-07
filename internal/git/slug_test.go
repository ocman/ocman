package git

import (
	"testing"
)

func TestSlugForBranch(t *testing.T) {
	tests := []struct {
		name   string
		branch string
		want   string
	}{
		// Simple cases
		{"plain", "main", "main"},
		{"already-slug", "feature-login", "feature-login"},

		// Slashes
		{"single-slash", "feature/login", "feature-login"},
		{"multi-slash", "user/dries/wt-feature", "user-dries-wt-feature"},

		// Capitals
		{"capitals", "Feature/Login", "feature-login"},
		{"all-caps", "MAIN", "main"},

		// Allowed punctuation
		{"underscores", "feature_login", "feature_login"},
		{"dots", "v1.2.3", "v1.2.3"},

		// Disallowed chars stripped
		{"spaces", "feature login", "feature-login"},
		{"colons", "feature:login", "feature-login"},
		{"unicode", "féature/lögin", "f-ature-l-gin"},

		// Collapse runs
		{"collapse-dashes", "feature--login", "feature-login"},
		{"collapse-from-strip", "feat!!!ure", "feat-ure"},

		// Trim
		{"trim-leading-dash", "-feature", "feature"},
		{"trim-trailing-dash", "feature-", "feature"},
		{"trim-leading-dot", ".hidden", "hidden"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SlugForBranch(tt.branch)
			if got != tt.want {
				t.Errorf("SlugForBranch(%q) = %q, want %q", tt.branch, got, tt.want)
			}
		})
	}
}
