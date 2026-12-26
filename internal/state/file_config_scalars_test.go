package state

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFileConfigFalseSpellingsDisableSecuritySettings(t *testing.T) {
	for _, spelling := range []string{"false", "False", "FALSE"} {
		t.Run(spelling, func(t *testing.T) {
			db := openTestStateDB(t)
			path := filepath.Join(t.TempDir(), "config.yaml")
			data := "version: 1\nsettings:\n  sharing_enabled: " + spelling + "\n"
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			if err := db.EnableFileConfig(t.Context(), path); err != nil {
				t.Fatal(err)
			}
			if value, ok, err := db.GetSetting(t.Context(), "sharing_enabled"); err != nil || !ok || value != "false" {
				t.Fatalf("sharing was enabled: %q, %v", value, err)
			}
		})
	}
}

// Config files written before the setting was removed must keep loading.
func TestFileConfigIgnoresRetiredSettings(t *testing.T) {
	db := openTestStateDB(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("version: 1\nsettings:\n  worktree.inherit_permissions: false\n  beta.factory: true\n  judge_model: p/m\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := db.EnableFileConfig(t.Context(), path); err != nil {
		t.Fatalf("a retired setting stopped startup: %v", err)
	}
	if err := db.SetSetting(t.Context(), "judge_model", "p/other"); err != nil {
		t.Fatalf("a retired setting blocked saving: %v", err)
	}
	if value, ok, err := db.GetSetting(t.Context(), "judge_model"); err != nil || !ok || value != "p/other" {
		t.Fatalf("judge_model = %q, %v, %v", value, ok, err)
	}
}
