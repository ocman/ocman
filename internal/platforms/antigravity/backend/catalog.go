package backend

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"golang.org/x/sync/singleflight"
)

const (
	// ModelProvider is the provider half of Antigravity model references,
	// "antigravity/<model>"; ACP configuration sends the model ID alone.
	ModelProvider     = "antigravity"
	ModelProviderName = "Antigravity"

	catalogTTL     = 10 * time.Minute
	catalogTimeout = 15 * time.Second
)

// ModelCatalog caches the model list reported by `agy models` so browsing the
// composer catalog never launches a supervisor or ACP session.
type ModelCatalog struct {
	mu     sync.Mutex
	cli    string
	models []platforms.SessionModel
	at     time.Time
	flight singleflight.Group
	list   func(context.Context, string) ([]byte, error)
	joined func() // test seam: called after joining flight.DoChan
}

// DirectoryCatalog returns the cached Antigravity model catalog, refreshing it
// via `cli models` when stale or unpopulated.
func (c *ModelCatalog) DirectoryCatalog(ctx context.Context, cli string) (*platforms.DirectoryCatalog, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if models, ok := c.cached(cli); ok {
		return directoryCatalog(models), nil
	}
	ch := c.flight.DoChan(cli, func() (any, error) {
		if models, ok := c.cached(cli); ok {
			return models, nil
		}
		runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), catalogTimeout)
		defer cancel()
		data, err := c.runList(runCtx, cli)
		if err != nil {
			return nil, fmt.Errorf("listing Antigravity models: %w", err)
		}
		models := ParseModels(data)
		if len(models) == 0 {
			slog.Warn("Antigravity model catalog returned no models", "cli", cli, "bytes", len(data))
			return models, nil
		}
		c.mu.Lock()
		c.cli, c.models, c.at = cli, models, time.Now()
		c.mu.Unlock()
		return models, nil
	})
	if c.joined != nil {
		c.joined()
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return directoryCatalog(res.Val.([]platforms.SessionModel)), nil
	}
}

func (c *ModelCatalog) cached(cli string) ([]platforms.SessionModel, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at.IsZero() || c.cli != cli || time.Since(c.at) >= catalogTTL {
		return nil, false
	}
	return c.models, true
}

func (c *ModelCatalog) runList(ctx context.Context, cli string) ([]byte, error) {
	if c.list != nil {
		return c.list(ctx, cli)
	}
	cmd := exec.CommandContext(ctx, cli, "models")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			if detail := strings.TrimSpace(string(exitErr.Stderr)); detail != "" {
				return nil, fmt.Errorf("%w: %s", err, detail)
			}
		}
		return nil, err
	}
	return out, nil
}

// ParseModels parses the two-column stdout table produced by `agy models`.
func ParseModels(data []byte) []platforms.SessionModel {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	seen := map[string]bool{}
	models := []platforms.SessionModel{}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.ContainsFunc(line, isUnsafeControl) {
			continue
		}
		sep := strings.IndexFunc(line, unicode.IsSpace)
		var id, name string
		if sep < 0 {
			id, name = line, line
		} else {
			id = line[:sep]
			name = strings.TrimSpace(line[sep:])
			if name == "" {
				name = id
			}
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		models = append(models, platforms.SessionModel{
			Provider:     ModelProvider,
			ProviderName: ModelProviderName,
			Model:        id,
			ModelName:    name,
			IsAvailable:  true,
		})
	}
	return models
}

// isUnsafeControl rejects escape sequences but allows the tab column separator.
func isUnsafeControl(r rune) bool { return r != '\t' && unicode.IsControl(r) }

func directoryCatalog(models []platforms.SessionModel) *platforms.DirectoryCatalog {
	copied := make([]platforms.SessionModel, len(models))
	copy(copied, models)
	return &platforms.DirectoryCatalog{
		Models: &platforms.SessionModelsResponse{
			HasProviders: true,
			Models:       copied,
		},
		Agents:         []platforms.AgentCatalogEntry{},
		Commands:       []platforms.SlashCommandEntry{},
		LiveConnection: true,
	}
}

func normalizeModel(ref string) string {
	ref = strings.TrimSpace(ref)
	if _, slug, ok := strings.Cut(ref, "/"); ok {
		return strings.TrimSpace(slug)
	}
	return ref
}

func configureModel(ctx context.Context, c *acpexec.Client, sessionID, ref string) error {
	model := normalizeModel(ref)
	if model == "" {
		return nil
	}
	_, err := c.SetConfigOption(ctx, acp.SetSessionConfigOptionRequest{
		ValueId: &acp.SetSessionConfigOptionValueId{
			SessionId: acp.SessionId(sessionID),
			ConfigId:  "model",
			Value:     acp.SessionConfigValueId(model),
		},
	})
	return err
}
