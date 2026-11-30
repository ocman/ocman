package local

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

func TestBrowseSkillFiles(t *testing.T) {
	parent := t.TempDir()
	skill := filepath.Join(parent, "review")
	for name, content := range map[string]string{
		"outside.md": "outside", "review/SKILL.md": "# Review", "review/references/guide.md": "guide",
		"review/.git/config": "git config",
	} {
		path := filepath.Join(parent, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{"linked.md": "../outside.md", "linked-dir": "..", "internal.md": "SKILL.md"} {
		if err := os.Symlink(target, filepath.Join(skill, name)); err != nil {
			t.Fatal(err)
		}
	}

	h := &Host{}
	definition := filepath.Join(skill, "SKILL.md")
	listed, err := h.BrowseSkillFiles(t.Context(), definition, "")
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(listed.List.Files)
	if !slices.Equal(listed.List.Files, []string{"SKILL.md", "references/guide.md"}) || listed.List.Root != "" || listed.List.Truncated {
		t.Fatalf("list = %+v", listed.List)
	}
	file, err := h.BrowseSkillFiles(t.Context(), definition, "references/guide.md")
	if err != nil || file.File.Content != "guide" || file.File.Path != "references/guide.md" {
		t.Fatalf("read = %+v, %v", file, err)
	}
	for _, path := range []string{"missing", "references", "../outside.md", filepath.Join(parent, "outside.md"), "linked.md", "linked-dir/outside.md", "internal.md", ".git/config"} {
		t.Run(path, func(t *testing.T) {
			if file, err := h.BrowseSkillFiles(t.Context(), definition, path); !errors.Is(err, platforms.ErrNotFound) {
				t.Fatalf("read %q = %+v, %v", path, file, err)
			}
		})
	}
	for _, definition := range []string{"SKILL.md", "/SKILL.md", filepath.Join(parent, "SKILL.md"), filepath.Join(parent, "outside.md")} {
		if result, err := h.BrowseSkillFiles(t.Context(), definition, ""); !errors.Is(err, platforms.ErrNotFound) {
			t.Fatalf("invalid skill = %+v, %v", result, err)
		}
	}
}
