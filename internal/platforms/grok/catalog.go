package grok

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

const catalogTimeout = 15 * time.Second

// modelCatalog caches the output of `grok models`, which uses no quota, until
// a connection check drops it.
type modelCatalog struct {
	home string // the Grok home to list for; unused by the supervisor
	gen  atomic.Uint64
	sem  chan struct{} // guards the fields below and serializes listing
	// loaded is one more than the generation models was read in; 0 is empty.
	loaded uint64
	cli    string
	models []platforms.SessionModel
}

func newModelCatalog(home string) *modelCatalog {
	return &modelCatalog{home: home, sem: make(chan struct{}, 1)}
}

// RefreshModelCatalog drops the cached list on an explicit connection check, so
// models of a new sign-in appear without restarting.
func (p *Platform) RefreshModelCatalog() { p.catalog.gen.Add(1) }

func (c *modelCatalog) DirectoryCatalog(ctx context.Context, cli string) (*platforms.DirectoryCatalog, error) {
	models, err := c.list(ctx, cli)
	if err != nil {
		return nil, err
	}
	return &platforms.DirectoryCatalog{
		Models:         &platforms.SessionModelsResponse{HasProviders: true, Models: append([]platforms.SessionModel{}, models...)},
		Agents:         []platforms.AgentCatalogEntry{},
		Commands:       []platforms.SlashCommandEntry{},
		LiveConnection: true,
	}, nil
}

// ResolveModel never lists the models, so a failing list cannot block a send.
// Grok rejects an unknown model itself, and offers no reasoning levels.
func (*modelCatalog) ResolveModel(_ context.Context, _, model, level string) (string, error) {
	if level != "" {
		return "", platforms.ErrUnsupported
	}
	return acpexec.NormalizeModel(model), nil
}

func (c *modelCatalog) list(ctx context.Context, cli string) ([]platforms.SessionModel, error) {
	ctx, cancel := context.WithTimeout(ctx, catalogTimeout)
	defer cancel()
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	gen := c.gen.Load() + 1
	if c.loaded == gen && c.cli == cli {
		return c.models, nil
	}
	cmd := exec.CommandContext(ctx, cli, "--no-auto-update", "models")
	cmd.Env, cmd.WaitDelay = childEnv(c.home), time.Second
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if detail := strings.TrimSpace(string(exit.Stderr)); detail != "" {
				err = fmt.Errorf("%w: %s", err, detail)
			}
		}
		return nil, fmt.Errorf("listing Grok models: %w", err)
	}
	models := parseModels(out)
	if len(models) != 0 {
		c.loaded, c.cli, c.models = gen, cli, models
	}
	return models, nil
}

// parseModels reads the list after "Available models:", one model per line with
// an optional bullet and note: "  * grok-4.7 (default)".
func parseModels(data []byte) []platforms.SessionModel {
	var models []platforms.SessionModel
	seen, started := map[string]bool{}, false
	for scanner := bufio.NewScanner(bytes.NewReader(data)); scanner.Scan(); {
		line := strings.TrimSpace(scanner.Text())
		if !started {
			started = line == "Available models:"
			continue
		}
		if line == "" && len(models) != 0 {
			break
		}
		fields := strings.Fields(strings.TrimLeft(line, "*- "))
		if len(fields) == 0 || strings.ContainsFunc(line, unicode.IsControl) || seen[fields[0]] {
			continue
		}
		seen[fields[0]] = true
		models = append(models, platforms.SessionModel{Provider: ID, ProviderName: platforms.DisplayName(ID),
			Model: fields[0], ModelName: fields[0], IsAvailable: true})
	}
	return models
}
