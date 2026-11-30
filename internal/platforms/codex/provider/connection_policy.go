package codexprovider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

var errNamedProjectConfig = errors.New("named Codex cannot run with native project configuration; remove project .codex/config.toml or use the legacy machine integration")

// Named accounts intentionally do not support native project config: its
// provider/profile/auth overrides can replace the selected account. Recheck
// before every create/resume/send, including already loaded sessions.
func (a *acpExecution) checkConnectionProject(ctx context.Context, directory string) error {
	if !a.b.opts.ConnectionAccount {
		return nil
	}
	if !filepath.IsAbs(directory) {
		return fmt.Errorf("named Codex requires an explicit project directory")
	}
	cwd, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return fmt.Errorf("named Codex project directory is unavailable")
	}
	var ancestorConfig bool
	for root := cwd; ; root = filepath.Dir(root) {
		if _, err := os.Lstat(filepath.Join(root, ".codex", "config.toml")); err == nil {
			if root == cwd {
				return errNamedProjectConfig
			}
			ancestorConfig = true
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("named Codex cannot inspect project configuration")
		}
		if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
			if ancestorConfig {
				return errNamedProjectConfig
			}
			return nil
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("named Codex cannot inspect project configuration")
		}
		if filepath.Dir(root) == root {
			break
		}
	}
	if !ancestorConfig {
		return nil
	}
	// Without a Git root, an ancestor config (often ~/.codex/config.toml)
	// may be outside the native project. Ask the account-pinned reader.
	return a.checkNativeProjectLayers(ctx, cwd)
}

func (a *acpExecution) checkNativeProjectLayers(ctx context.Context, cwd string) error {
	const unavailable = "named Codex could not verify project configuration for this directory"
	c, _, err := a.b.conn(ctx)
	if err != nil || c.Info.CodexHome == "" || c.Info.CodexHome != a.b.opts.Home {
		return errors.New(unavailable)
	}
	var config struct {
		Layers []struct{ Name struct{ Type string } }
	}
	params := map[string]any{"cwd": cwd, "includeLayers": true}
	if err := c.Call(ctx, "config/read", params, &config); err != nil || len(config.Layers) == 0 {
		return errors.New(unavailable)
	}
	for _, layer := range config.Layers {
		// Reject even disabled project layers. A later trust decision must
		// not silently change which config an already loaded session uses.
		switch layer.Name.Type {
		case "packagedDefaults", "system", "user", "sessionFlags":
		case "project":
			return errNamedProjectConfig
		default:
			return errors.New(unavailable)
		}
	}
	return nil
}
