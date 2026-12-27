// Package opencodeskills makes bundled skills discoverable by OpenCode.
package opencodeskills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ocman/ocman/internal/mcpskills"
	log "github.com/sirupsen/logrus"
)

// ErrUserOwned reports a path the user controls that a skill cannot replace.
// Everything else InstallAt could provision is in place.
var ErrUserOwned = errors.New("user-owned OpenCode path")

// InstallAt extracts skills into the specified data home and links them into
// the connection's config directory without replacing user-owned skill paths.
func InstallAt(dataHome, configDir string, skills map[string][]byte) error {
	return installAt(dataHome, configDir, skills, (*os.Root).Remove)
}

func installAt(dataHome, configDir string, skills map[string][]byte, unlink func(*os.Root, string) error) error {
	if !filepath.IsAbs(dataHome) || !filepath.IsAbs(configDir) {
		return fmt.Errorf("OpenCode data and config directories must be absolute")
	}
	if len(skills) == 0 {
		return nil
	}
	config, err := openDirectory(configDir)
	if err != nil {
		return err
	}
	defer config.Close()
	if err := config.Mkdir("skills", 0755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if info, err := config.Lstat("skills"); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("%w: expected a real OpenCode skills directory at %s", ErrUserOwned, filepath.Join(configDir, "skills"))
	}
	data, err := openDirectory(dataHome)
	if err != nil {
		return err
	}
	defer data.Close()
	if _, active := skills[mcpskills.RetiredFactorySkill]; !active {
		if err := unlinkRetiredFactorySkill(config, data, dataHome, unlink); err != nil {
			log.WithError(err).WithField("config_dir", configDir).Warn("OpenCode skills: could not unlink retired Factory skill")
		}
	}
	var conflicts error
	for name, content := range skills {
		if name == "." || name == ".." || filepath.Base(name) != name {
			return fmt.Errorf("invalid OpenCode skill name %q", name)
		}
		relative := filepath.Join("ocman", "opencode", "skills", name)
		target := filepath.Join(dataHome, relative)
		link := filepath.Join("skills", name)
		_, linkErr := config.Lstat(link)
		if linkErr == nil {
			if destination, err := config.Readlink(link); err != nil || destination != target {
				conflicts = errors.Join(conflicts, fmt.Errorf("%w: OpenCode skill path %s conflicts with the bundled skill; move or remove the existing entry to retry", ErrUserOwned, filepath.Join(configDir, link)))
				continue
			}
		} else if !errors.Is(linkErr, os.ErrNotExist) {
			return linkErr
		}
		if err := data.MkdirAll(relative, 0755); err != nil {
			return err
		}
		if err := data.WriteFile(filepath.Join(relative, "SKILL.md"), content, 0644); err != nil {
			return err
		}
		if linkErr == nil {
			continue
		}
		if err := config.Symlink(target, link); err != nil {
			return fmt.Errorf("linking skill %q: %w", name, err)
		}
	}
	return conflicts
}

// Keep the verified data copy so every config sharing this data home can
// independently retire its own link during provisioning.
func unlinkRetiredFactorySkill(config, data *os.Root, dataHome string, unlink func(*os.Root, string) error) error {
	link := filepath.Join("skills", mcpskills.RetiredFactorySkill)
	skillsDir := filepath.Join("ocman", "opencode", "skills")
	destination, err := config.Readlink(link)
	if err != nil || destination != filepath.Join(dataHome, skillsDir, mcpskills.RetiredFactorySkill) {
		return nil
	}
	skill, err := mcpskills.OpenRetiredFactorySkill(data, skillsDir)
	if skill == nil {
		return err
	}
	defer skill.Close()
	if err := unlink(config, link); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func openDirectory(path string) (*os.Root, error) {
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("expected a real directory at %s", path)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
		_ = root.Close()
		return nil, fmt.Errorf("directory changed while opening %s", path)
	}
	return root, nil
}
