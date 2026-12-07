package state

import "testing"

func TestDefaultPlatformIsAlwaysEnabled(t *testing.T) {
	db, err := Open(t.TempDir() + "/state.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	enabled := []string{"claudecode"}
	db.SetEnabledPlatforms(func() []string { return enabled })
	for _, tc := range []struct {
		saved   string
		enabled []string
		want    string
	}{
		{"", []string{"claudecode"}, "claudecode"},                       // Claude-only: never the disabled OpenCode
		{"opencode", []string{"claudecode"}, "claudecode"},               // a stale saved choice falls back
		{"", []string{"opencode", "claudecode"}, "opencode"},             // OpenCode stays the default when installed
		{"claudecode", []string{"opencode", "claudecode"}, "claudecode"}, // the saved choice wins when enabled
		{"gone", []string{"zeta", "beta"}, "beta"},                       // else the lowest enabled id
		{"gone", nil, "gone"},                                            // nothing known: unfiltered
	} {
		enabled = tc.enabled
		if err := db.SetSetting(t.Context(), DefaultPlatformSetting, tc.saved); err != nil {
			t.Fatal(err)
		}
		if got, err := db.DefaultPlatform(t.Context()); err != nil || got != tc.want {
			t.Errorf("saved %q, enabled %v: default = %q, %v; want %q", tc.saved, tc.enabled, got, err, tc.want)
		}
	}
}
