// Package opencodeskills makes bundled skills discoverable by OpenCode.
package opencodeskills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Install makes skills available in the active OpenCode configuration.
func Install(skills map[string][]byte) error {
	dataHome, configHome, err := homes()
	if err != nil {
		return err
	}
	return InstallAt(dataHome, configHome, skills)
}

// InstallAt extracts skills into the specified data home and links them into
// the connection's config directory without replacing user-owned skill paths.
func InstallAt(dataHome, configDir string, skills map[string][]byte) error {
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
	if info, err := config.Lstat("skills"); err != nil || !info.IsDir() {
		return fmt.Errorf("expected a real OpenCode skills directory at %s", filepath.Join(configDir, "skills"))
	}
	data, err := openDirectory(dataHome)
	if err != nil {
		return err
	}
	defer data.Close()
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
				conflicts = errors.Join(conflicts, fmt.Errorf("OpenCode skill path %s conflicts with the bundled skill; move or remove the existing entry to retry", filepath.Join(configDir, link)))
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

// Remove unlinks a retired skill only when its discovery path is still the
// exact symlink created by Install. Extracted data and user paths are preserved.
func Remove(name string) error {
	dataHome, configHome, err := homes()
	if err != nil {
		return err
	}
	targetDir := filepath.Join(dataHome, "ocman", "opencode", "skills", name)
	link := filepath.Join(configHome, "skills", name)
	destination, err := os.Readlink(link)
	if err != nil || destination != targetDir {
		return nil
	}
	return os.Remove(link)
}

func homes() (string, string, error) {
	dataHome := os.Getenv("XDG_DATA_HOME")
	configHome := os.Getenv("OPENCODE_CONFIG_DIR")
	if xdg := os.Getenv("XDG_CONFIG_HOME"); configHome == "" && xdg != "" {
		configHome = filepath.Join(xdg, "opencode")
	}
	if dataHome != "" && configHome != "" {
		return dataHome, configHome, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	if dataHome == "" {
		dataHome = filepath.Join(home, ".local", "share")
	}
	if configHome == "" {
		configHome = filepath.Join(home, ".config", "opencode")
	}
	return dataHome, configHome, nil
}
