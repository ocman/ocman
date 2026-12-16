package platforms

import "testing"

func TestValidateNativeModel(t *testing.T) {
	for _, tc := range []struct {
		kind, model string
		valid       bool
	}{
		{"claudecode", "anthropic/claude-opus-4", true},
		{"claudecode", "sonnet", true},
		{"claudecode", "", true},
		{"claudecode", "openai/gpt-5", false},
		{"claudecode", "anthropic/", false},
		{"opencode", "openai/gpt-5", true},
	} {
		t.Run(tc.kind+"/"+tc.model, func(t *testing.T) {
			err := ValidateNativeModel(ID(tc.kind), tc.model)
			if tc.valid != (err == nil) {
				t.Fatalf("err = %v, want valid %v", err, tc.valid)
			}
		})
	}
}
