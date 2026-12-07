package platforms

import "testing"

func TestModelReferences(t *testing.T) {
	for ref, want := range map[string]struct {
		platform ID
		model    string
		selects  ID
	}{
		"":                                   {"", "", ""},
		"anthropic/claude-sonnet-4-5":        {"", "anthropic/claude-sonnet-4-5", OpenCodeID},
		"claudecode:anthropic/sonnet":        {"claudecode", "anthropic/sonnet", "claudecode"},
		"openrouter/meta-llama/llama-3:free": {"", "openrouter/meta-llama/llama-3:free", OpenCodeID},
		"sonnet":                             {"", "sonnet", OpenCodeID},
		":anthropic/x":                       {"", ":anthropic/x", OpenCodeID},
	} {
		platform, model := SplitModel(ref)
		if platform != want.platform || model != want.model || ModelPlatform(ref) != want.selects {
			t.Errorf("%q = %q %q selects %q", ref, platform, model, ModelPlatform(ref))
		}
		if ref != "" && ref[0] != ':' && QualifyModel(ModelPlatform(ref), model) != ref {
			t.Errorf("%q does not round-trip: %q", ref, QualifyModel(ModelPlatform(ref), model))
		}
	}
	if QualifyModel("claudecode", "") != "" || QualifyModel("", "a/b") != "a/b" {
		t.Error("empty qualify")
	}
	if m, err := ModelFor("claudecode", "claudecode:anthropic/sonnet"); err != nil || m != "anthropic/sonnet" {
		t.Errorf("own prefix = %q %v", m, err)
	}
	if m, err := ModelFor("claudecode", "anthropic/sonnet"); err != nil || m != "anthropic/sonnet" {
		t.Errorf("unprefixed = %q %v", m, err)
	}
	if _, err := ModelFor(OpenCodeID, "claudecode:anthropic/sonnet"); err == nil {
		t.Error("foreign prefix accepted")
	}
}
