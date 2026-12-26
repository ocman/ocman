package claudeprovider

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWritePluginRetiresOnlyUneditedFactorySkill(t *testing.T) {
	old, err := os.ReadFile("../../../mcpskills/testdata/retired-factory-skill.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"managed", "edited", "redirected"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			plugin, err := WritePlugin(root, map[string][]byte{"ocman-factory": old}, "")
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(plugin, "skills", "ocman-factory")
			skill := filepath.Join(dir, "SKILL.md")
			switch name {
			case "edited":
				if err := os.WriteFile(skill, append([]byte{'x'}, old[1:]...), 0o644); err != nil {
					t.Fatal(err)
				}
			case "redirected":
				target := filepath.Join(t.TempDir(), "skill")
				if err := os.Rename(dir, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, dir); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := WritePlugin(root, nil, ""); err != nil {
				t.Fatal(err)
			}
			_, err = os.Stat(skill)
			if name == "managed" && !os.IsNotExist(err) || name != "managed" && err != nil {
				t.Fatalf("retired skill file for %s: %v", name, err)
			}
		})
	}
}
