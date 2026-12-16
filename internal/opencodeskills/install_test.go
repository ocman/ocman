package opencodeskills

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInstall(t *testing.T) {
	dataHome, configHome := t.TempDir(), t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	userSkill := filepath.Join(configHome, "opencode", "skills", "user-skill")
	if err := os.MkdirAll(userSkill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Install(map[string][]byte{"ocman": []byte("skill"), "user-skill": []byte("ignored")}); err == nil {
		t.Fatal("existing user skill conflict was not reported")
	}
	target := filepath.Join(dataHome, "ocman", "opencode", "skills", "ocman", "SKILL.md")
	if content, err := os.ReadFile(target); err != nil || string(content) != "skill" {
		t.Fatalf("skill = %q, %v", content, err)
	}
	link := filepath.Join(configHome, "opencode", "skills", "ocman")
	if destination, err := os.Readlink(link); err != nil || destination != filepath.Dir(target) {
		t.Fatalf("link = %q, %v", destination, err)
	}
}

func TestInstallAtRejectsRedirectedSkillsAndPreservesConflicts(t *testing.T) {
	for _, kind := range []string{"redirected directory", "stale link", "foreign link"} {
		t.Run(kind, func(t *testing.T) {
			data, config, other := t.TempDir(), t.TempDir(), t.TempDir()
			skills := filepath.Join(config, "skills")
			link, target := skills, other
			if kind != "redirected directory" {
				if err := os.Mkdir(skills, 0700); err != nil {
					t.Fatal(err)
				}
				link = filepath.Join(skills, "ocman")
				if kind == "stale link" {
					target = filepath.Join(other, "ocman", "opencode", "skills", "ocman")
				}
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			if err := InstallAt(data, config, map[string][]byte{"ocman": []byte("skill")}); err == nil {
				t.Error("provisioning reported success with a conflicting path")
			}
			if got, err := os.Readlink(link); err != nil || got != target {
				t.Errorf("existing link changed: %q, %v", got, err)
			}
			if entries, err := os.ReadDir(other); err != nil || len(entries) != 0 {
				t.Errorf("unexpected writes outside the config: %v, %v", entries, err)
			}
		})
	}
}

func TestInstallHonorsExplicitConfigDirectory(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	global := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", global)
	config := t.TempDir()
	t.Setenv("OPENCODE_CONFIG_DIR", config)
	if err := Install(map[string][]byte{"ocman": []byte("skill")}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(config, "skills", "ocman", "SKILL.md")); err != nil || string(got) != "skill" {
		t.Fatalf("skill = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(global, "opencode")); !os.IsNotExist(err) {
		t.Fatalf("global config unexpectedly touched: %v", err)
	}
	if err := InstallAt(t.TempDir(), "", nil); err == nil {
		t.Fatal("accepted missing config directory")
	}
}

func TestRemoveRetiredSkillOnlyUnlinksOcmanOwnedPath(t *testing.T) {
	dataHome, configHome := t.TempDir(), t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	if err := Install(map[string][]byte{"retired": []byte("skill")}); err != nil {
		t.Fatal(err)
	}
	if err := Remove("retired"); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(configHome, "opencode", "skills", "retired")
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("owned link still exists: %v", err)
	}
	targetDir := filepath.Join(dataHome, "ocman", "opencode", "skills", "retired")
	if content, err := os.ReadFile(filepath.Join(targetDir, "SKILL.md")); err != nil || string(content) != "skill" {
		t.Fatalf("extracted data = %q, %v", content, err)
	}

	if err := os.MkdirAll(link, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Remove("retired"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(link); err != nil {
		t.Fatalf("user-owned skill removed: %v", err)
	}
}

func TestRemoveRetiredSkillPreservesForeignSymlinkAndData(t *testing.T) {
	dataHome, configHome := t.TempDir(), t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHome)
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	targetDir := filepath.Join(dataHome, "ocman", "opencode", "skills", "retired")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(t.TempDir(), "foreign")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(configHome, "opencode", "skills", "retired")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreign, link); err != nil {
		t.Fatal(err)
	}

	if err := Remove("retired"); err != nil {
		t.Fatal(err)
	}
	if destination, err := os.Readlink(link); err != nil || destination != foreign {
		t.Fatalf("foreign link = %q, %v", destination, err)
	}
	if _, err := os.Stat(targetDir); err != nil {
		t.Fatalf("unverified data removed: %v", err)
	}
}
