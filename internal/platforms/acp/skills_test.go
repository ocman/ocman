package acpexec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncSkills(t *testing.T) {
	home := t.TempDir()
	path := func(name string) string { return filepath.Join(home, "skills", name, "SKILL.md") }
	install := func(skills map[string][]byte) {
		t.Helper()
		if err := SyncSkills(home, skills); err != nil {
			t.Fatal(err)
		}
	}
	install(map[string][]byte{"ocman-old": []byte("retire"), "ocman-new": []byte("v1"), "ocman-edited": []byte("original")})
	companion := filepath.Join(filepath.Dir(path("ocman-old")), "notes.txt")
	if err := os.WriteFile(companion, []byte("mine"), 0600); err != nil {
		t.Fatal(err)
	}
	edited, err := os.ReadFile(path("ocman-edited"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path("ocman-edited"), append([]byte("my edit"), edited...), 0600); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := os.Symlink(other, filepath.Dir(path("ocman-linked"))); err != nil {
		t.Fatal(err)
	}
	install(map[string][]byte{"ocman-new": []byte("v2"), "ocman-linked": []byte("skip")})
	for name, prefix := range map[string]string{"ocman-new": "v2", "ocman-edited": "my edit"} {
		data, err := os.ReadFile(path(name))
		if err != nil || !strings.HasPrefix(string(data), prefix) {
			t.Fatalf("%s: %q %v", name, data, err)
		}
	}
	for _, name := range []string{"ocman-old", "ocman-linked"} {
		if _, err := os.Stat(path(name)); !os.IsNotExist(err) {
			t.Fatalf("unexpected skill %s: %v", name, err)
		}
	}
	install(map[string][]byte{"ocman-old": []byte("restored")})
	if data, err := os.ReadFile(path("ocman-old")); err != nil || !strings.HasPrefix(string(data), "restored") {
		t.Fatalf("missing reinstalled skill: %q %v", data, err)
	}
	if data, err := os.ReadFile(companion); err != nil || string(data) != "mine" {
		t.Fatal("lost companion file")
	}
	if err := SyncSkills(home, map[string][]byte{"ocman-../bad": nil}); err == nil {
		t.Fatal("accepted invalid path")
	}
	if err := os.Symlink(other, filepath.Join(other, "skills")); err != nil {
		t.Fatal(err)
	}
	if err := SyncSkills(other, map[string][]byte{}); err == nil {
		t.Fatal("followed symlinked root")
	}
}
