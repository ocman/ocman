package acpexec

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ocman/ocman/internal/mcpauth"
)

// SyncSkills installs embedded skills in the agent's discovery directory.
// A nil catalogue disables installation. An empty one retires all managed skills.
func SyncSkills(home string, skills map[string][]byte) error {
	if skills == nil {
		return nil
	}
	if !filepath.IsAbs(home) {
		return errors.New("ACP skill home must be absolute")
	}
	dir := filepath.Join(home, "skills")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("expected a private skills directory at %s", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !strings.HasPrefix(name, "ocman-") {
			continue
		}
		path := filepath.Join(dir, name, "SKILL.md")
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > 1<<20 {
			continue
		}
		current, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		// Only update or retire unmodified copies. Leave other files in place.
		i := bytes.LastIndex(current, []byte(skillMarker))
		if i < 0 || !bytes.Equal(current, managedSkill(current[:i])) {
			continue
		}
		if body, ok := skills[name]; ok {
			if !bytes.Equal(current[:i], body) {
				if err := mcpauth.WritePrivateFile(path, managedSkill(body)); err != nil {
					return err
				}
			}
		} else {
			if err := os.Remove(path); err != nil {
				return err
			}
			_ = os.Remove(filepath.Dir(path)) // only if empty
		}
	}
	for name, body := range skills {
		if !strings.HasPrefix(name, "ocman-") || filepath.Base(name) != name {
			return fmt.Errorf("invalid embedded skill name %q", name)
		}
		target := filepath.Join(dir, name)
		if err := os.Mkdir(target, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		info, err := os.Lstat(target)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			continue
		}
		path := filepath.Join(target, "SKILL.md")
		if _, err := os.Lstat(path); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := installMissingSkill(path, managedSkill(body)); err != nil {
			return err
		}
	}
	return nil
}

// Publish a complete definition without replacing a concurrent user edit.
func installMissingSkill(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".skill-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := os.Link(f.Name(), path); !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

const skillMarker = "\n<!-- ocman-managed: "

func managedSkill(body []byte) []byte {
	return fmt.Appendf(bytes.Clone(body), "%s%x -->\n", skillMarker, sha256.Sum256(body))
}
