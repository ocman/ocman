package junie

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

const (
	catalogTimeout = 30 * time.Second
	deleteTimeout  = 5 * time.Second
	modelPrefix    = ID + "/"
	effortSuffix   = "@effort="
)

// Junie opens a session before it has found its models, and publishes them in
// steps: first those it knows, then those of local servers, which it gives two
// seconds to answer. Until then it refuses to select a model or run a prompt.
// These are variables so tests can shorten them.
var (
	modelWait   = 5 * time.Second // for a model, within the 10 seconds a send can take
	modelSettle = 3 * time.Second // without a change before the list is complete
)

// modelCatalog caches the models a new Junie session offers until a connection
// check drops them. `junie list-models` is no substitute: it lists models the
// account can't use, under other names.
type modelCatalog struct {
	home, dir, version string // unused by the supervisor, which lists nothing
	gen                atomic.Uint64
	sem                chan struct{} // guards the fields below and serializes listing
	// loaded is one more than the generation models was read in; 0 is empty.
	loaded uint64
	cli    string
	models []platforms.SessionModel
}

func newModelCatalog(home, dir, version string) *modelCatalog {
	return &modelCatalog{home: home, dir: dir, version: version, sem: make(chan struct{}, 1)}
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
// Junie rejects an unknown model or effort itself. The result carries the effort
// and resolves to itself, because the supervisor resolves it again. It keeps the
// platform's prefix, because a model's own name can contain a slash.
func (*modelCatalog) ResolveModel(_ context.Context, _, model, level string) (string, error) {
	model = strings.TrimPrefix(strings.TrimSpace(model), modelPrefix)
	if level != "" {
		if strings.ContainsAny(level, "/@") {
			return "", platforms.ErrUnsupported
		}
		model, _ = splitEffort(model)
		model += effortSuffix + level
	}
	if model == "" {
		return "", nil
	}
	return modelPrefix + model, nil
}

func splitEffort(ref string) (model, effort string) {
	if i := strings.LastIndex(ref, effortSuffix); i >= 0 {
		return ref[:i], ref[i+len(effortSuffix):]
	}
	return ref, ""
}

// configure selects a resolved model, then its effort, whose choices depend on
// the model.
func configure(ctx context.Context, c *acpexec.Client, sessionID, ref string) error {
	model, effort := splitEffort(strings.TrimPrefix(ref, modelPrefix))
	for _, option := range []struct{ id, value string }{{"model", model}, {"effort", effort}} {
		if option.value == "" {
			continue
		}
		if _, err := c.SetConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
			SessionId: acp.SessionId(sessionID), ConfigId: acp.SessionConfigId(option.id), Value: acp.SessionConfigValueId(option.value),
		}}); err != nil {
			return err
		}
	}
	return nil
}

// awaitModel waits until the session offers the resolved model, or any model if
// ref is empty.
func awaitModel(ctx context.Context, c *acpexec.Client, sessionID, ref string) {
	model, _ := splitEffort(strings.TrimPrefix(ref, modelPrefix))
	awaitModels(ctx, c, acp.SessionId(sessionID), func(models []platforms.SessionModel) bool {
		return len(models) != 0 && (model == "" ||
			slices.ContainsFunc(models, func(m platforms.SessionModel) bool { return m.Model == model }))
	})
}

// awaitModels returns the models of a session once enough accepts them, or
// those published so far after modelWait.
func awaitModels(ctx context.Context, c *acpexec.Client, id acp.SessionId, enough func([]platforms.SessionModel) bool) []platforms.SessionModel {
	timeout := time.NewTimer(modelWait)
	defer timeout.Stop()
	for {
		options, changed := c.ConfigOptions(id)
		models := parseModels(options)
		if enough(models) {
			return models
		}
		select {
		case <-changed:
			continue
		case <-timeout.C:
		case <-c.Done():
		case <-ctx.Done():
		}
		return models
	}
}

// settledModels returns the models of a session once they stop changing.
func settledModels(ctx context.Context, c *acpexec.Client, id acp.SessionId) []platforms.SessionModel {
	models := awaitModels(ctx, c, id, func(m []platforms.SessionModel) bool { return len(m) != 0 })
	for len(models) != 0 {
		options, changed := c.ConfigOptions(id)
		models = parseModels(options)
		select {
		case <-changed:
			continue
		case <-time.After(modelSettle):
		case <-c.Done():
		case <-ctx.Done():
		}
		break
	}
	return models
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
	models, err := c.read(ctx, cli)
	if err != nil {
		return nil, fmt.Errorf("listing Junie models: %w", err)
	}
	if len(models) != 0 {
		c.loaded, c.cli, c.models = gen, cli, models
	}
	return models, nil
}

// read asks a new session for its models and deletes it. No prompt is sent, so
// it uses no quota.
func (c *modelCatalog) read(ctx context.Context, cli string) ([]platforms.SessionModel, error) {
	// An empty directory of its own has no project settings to load.
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return nil, err
	}
	client, err := acpexec.Start(ctx, acpexec.Options{Command: readCommand(cli), Env: childEnv(c.home), Version: c.version},
		acpexec.Handlers{Update: func(context.Context, acp.SessionNotification) error { return nil }})
	if err != nil {
		return nil, err
	}
	defer client.Close()
	session, err := client.NewSession(ctx, acp.NewSessionRequest{Cwd: c.dir, McpServers: []acp.McpServer{}})
	if signedOut(err) {
		return nil, errSignedOut
	}
	if err != nil {
		return nil, err
	}
	models := settledModels(ctx, client, session.SessionId)
	// A caller that stops waiting must not leave the session in the user's home.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), deleteTimeout)
	defer cancel()
	if _, err := client.DeleteSession(cleanup, acp.DeleteSessionRequest{SessionId: session.SessionId}); err != nil {
		return nil, fmt.Errorf("deleting the session used to list them: %w", err)
	}
	return models, ctx.Err() // cancelled, the list can be incomplete
}

func parseModels(options []acp.SessionConfigOption) []platforms.SessionModel {
	var models []platforms.SessionModel
	seen := map[acp.SessionConfigValueId]bool{}
	add := func(group string, options []acp.SessionConfigSelectOption) {
		for _, o := range options {
			if o.Value == "" || seen[o.Value] {
				continue
			}
			seen[o.Value] = true
			name := o.Name
			if name == "" {
				name = string(o.Value)
			}
			models = append(models, platforms.SessionModel{Provider: ID, ProviderName: platforms.DisplayName(ID),
				Model: string(o.Value), ModelName: name, Description: group, Reasoning: efforts(o.Meta), IsAvailable: true})
		}
	}
	for _, option := range options {
		if option.Select == nil || option.Select.Id != "model" {
			continue
		}
		if flat := option.Select.Options.Ungrouped; flat != nil {
			add("", *flat)
		}
		if groups := option.Select.Options.Grouped; groups != nil {
			for _, g := range *groups {
				add(g.Name, g.Options)
			}
		}
	}
	return models
}

// efforts reads the reasoning levels of a model, which only _meta has for models
// other than the selected one.
func efforts(meta acp.Meta) []string {
	var data struct {
		Air struct {
			ReasoningEfforts struct {
				Values []string `json:"values"`
			} `json:"reasoningEfforts"`
		} `json:"air"`
	}
	if json.Unmarshal(meta["jetbrains"], &data) != nil {
		return nil
	}
	return data.Air.ReasoningEfforts.Values
}
