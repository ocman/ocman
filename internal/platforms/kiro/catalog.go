package kiro

import (
	"context"
	"encoding/json"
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

// modelCatalog caches the output of `kiro-cli chat --list-models` until a
// connection check drops it. ACP offers models only inside a session, and Kiro
// stores every session it creates.
type modelCatalog struct {
	home string // the Kiro home to list for; unused by the supervisor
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
// Reasoning levels depend on the model and are not offered.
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
	cmd := exec.CommandContext(ctx, cli, "chat", "--list-models", "--format", "json")
	cmd.Env, cmd.WaitDelay = childEnv(c.home), time.Second
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if detail := strings.TrimSpace(string(exit.Stderr)); detail != "" {
				err = fmt.Errorf("%w: %s", err, detail)
			}
		}
		return nil, fmt.Errorf("listing Kiro models: %w", err)
	}
	models, err := parseModels(out)
	if err != nil {
		return nil, fmt.Errorf("listing Kiro models: %w", err)
	}
	if len(models) != 0 {
		c.loaded, c.cli, c.models = gen, cli, models
	}
	return models, nil
}

// parseModels reads the list, bare or under "models". Kiro does not document
// the field names, so both spellings of an ID and a name are accepted.
func parseModels(data []byte) ([]platforms.SessionModel, error) {
	type entry struct {
		ModelID   string `json:"model_id"`
		ID        string `json:"modelId"`
		ModelName string `json:"model_name"`
		CamelName string `json:"modelName"`
		PlainID   string `json:"id"`
		PlainName string `json:"name"`
	}
	var entries []entry
	if json.Unmarshal(data, &entries) != nil {
		var list struct {
			Models []entry `json:"models"`
		}
		if err := json.Unmarshal(data, &list); err != nil {
			return nil, errors.New("unexpected output")
		}
		entries = list.Models
	}
	var models []platforms.SessionModel
	seen := map[string]bool{}
	for _, e := range entries {
		name := firstOf(e.ModelName, e.CamelName, e.PlainName)
		id := firstOf(e.ModelID, e.ID, e.PlainID, name)
		if id == "" || seen[id] || strings.ContainsFunc(id+name, unicode.IsControl) {
			continue
		}
		seen[id] = true
		models = append(models, platforms.SessionModel{Provider: ID, ProviderName: platforms.DisplayName(ID),
			Model: id, ModelName: firstOf(name, id), IsAvailable: true})
	}
	if len(entries) != 0 && len(models) == 0 {
		return nil, errors.New("unexpected output")
	}
	return models, nil
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
