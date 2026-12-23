package opencodeskills

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInstall(t *testing.T) {
	dataHome, configHome := t.TempDir(), t.TempDir()
	userSkill := filepath.Join(configHome, "opencode", "skills", "user-skill")
	if err := os.MkdirAll(userSkill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := InstallAt(dataHome, filepath.Join(configHome, "opencode"), map[string][]byte{"ocman": []byte("skill"), "user-skill": []byte("ignored")}); err == nil {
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

func TestInstallAtRequiresAbsoluteDirectories(t *testing.T) {
	if err := InstallAt(t.TempDir(), "", nil); err == nil {
		t.Fatal("accepted missing config directory")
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
