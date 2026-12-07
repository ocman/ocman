package opencode

import (
	"testing"
)

// --- truncatePartOutput tests ---

func TestTruncateUTF8(t *testing.T) {
	tests := []struct {
		name, in string
		n        int
		want     string
	}{
		{"short", "abc", 5, "abc"},
		{"ascii", "abcdef", 3, "abc"},
		{"rune at limit", "ab€", 2, "ab"},
		{"straddling rune", "a€b", 2, "a"},
		{"invalid continuation run", "a\x80\x80\x80\x80\x80", 5, "a\x80\x80\x80\x80"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := truncateUTF8(tt.in, tt.n); got != tt.want {
				t.Errorf("truncateUTF8(%q, %d) = %q, want %q", tt.in, tt.n, got, tt.want)
			}
		})
	}
}

// --- convertOpenCodeMessages tests ---

// --- isSynthesizedTerminal tests ---

// --- computeMessageStats tests ---

// --- paginateUntyped tests ---

// --- filterPartsUntyped tests ---

// --- copyMap tests ---
