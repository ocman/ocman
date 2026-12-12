package codextransport

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/platforms/provider"
)

// ConnectionConfig pins a named account to its owner-resolved Codex home.
// ID is the immutable cnx_<uuid> identity, never the display name or platform ID.
type ConnectionConfig struct {
	ID, Home string
}

type connectionPaths struct {
	home, data, root string
	named            bool
}

func resolvePlatformPaths(ctx context.Context, cfg Config) (connectionPaths, error) {
	if cfg.Connection != nil {
		return resolveNamedPaths(ctx, cfg)
	}
	home, err := codexHome()
	if err != nil {
		return connectionPaths{}, fmt.Errorf("codex home unavailable: %w", err)
	}
	root := filepath.Join(cfg.DataDir, "codex-supervisor")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return connectionPaths{}, err
	}
	root, err = local.ProviderRoot(ctx, root)
	return connectionPaths{home: home, data: cfg.DataDir, root: root}, err
}

func resolveNamedPaths(ctx context.Context, cfg Config) (connectionPaths, error) {
	if err := ctx.Err(); err != nil {
		return connectionPaths{}, err
	}
	c := *cfg.Connection
	id, err := uuid.Parse(strings.TrimPrefix(c.ID, "cnx_"))
	if err != nil || c.ID != "cnx_"+id.String() || !filepath.IsAbs(c.Home) || !filepath.IsAbs(cfg.DataDir) {
		return connectionPaths{}, errors.New("named Codex connection requires a stable connection ID and explicit absolute home and state paths")
	}
	home, err := local.CanonicalProviderRoot(c.Home)
	if err != nil {
		return connectionPaths{}, fmt.Errorf("named Codex home unavailable: %w", err)
	}
	// The owner state directory is trusted. Below it, refuse symlink aliases
	// so two account roots cannot accidentally become one recovery key.
	root, err := provider.EnsurePrivateRuntimeDir(cfg.DataDir, "named Codex", "platform-connections", c.ID, "runtime", "codex-supervisor")
	if err != nil {
		return connectionPaths{}, err
	}
	return connectionPaths{home: home, data: filepath.Dir(root), root: root, named: true}, nil
}

func (p connectionPaths) runtimeIdentity(base string) string {
	if p.named {
		return base + "\x00connection-account/v2-project-policy"
	}
	return base
}
