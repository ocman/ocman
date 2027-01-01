package copilot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	log "github.com/sirupsen/logrus"
)

const catalogTimeout = 30 * time.Second

const (
	modelOptionID  = "model"
	effortOptionID = "reasoning_effort"
)

// modelCatalog caches the models Copilot offers for a new session, which is the
// only place it lists them. Listing sends no prompt.
type modelCatalog struct {
	home string // the Copilot home to list for; unused by the supervisor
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

// ResolveModel names a model and its reasoning level as copilot/<model>#<level>.
// The provider half stays, because the ID of a custom provider's model has a
// slash of its own. It never lists the models, so a failing list cannot block a
// send, and Copilot rejects an unknown model itself.
func (*modelCatalog) ResolveModel(_ context.Context, _, model, level string) (string, error) {
	model = strings.TrimPrefix(strings.TrimSpace(model), ID+"/")
	if model == "" {
		if level != "" {
			return "", platforms.ErrUnsupported
		}
		return "", nil
	}
	if level != "" {
		model += "#" + level
	}
	return ID + "/" + model, nil
}

// modelOption is one session config option and the value to set.
type modelOption struct{ id, value string }

// modelOptions splits what ResolveModel joined.
func modelOptions(ref string) []modelOption {
	name, level := strings.TrimPrefix(ref, ID+"/"), ""
	if i := strings.LastIndex(name, "#"); i > 0 {
		name, level = name[:i], name[i+1:]
	}
	options := []modelOption{{modelOptionID, name}}
	if level != "" {
		options = append(options, modelOption{effortOptionID, level})
	}
	return options
}

// configure selects a resolved model in an open session.
func configure(ctx context.Context, c *acpexec.Client, sessionID, ref string) error {
	for i, o := range modelOptions(ref) {
		if _, err := c.SetConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
			SessionId: acp.SessionId(sessionID), ConfigId: acp.SessionConfigId(o.id), Value: acp.SessionConfigValueId(o.value)}}); err != nil {
			if i > 0 {
				return &acpbackend.PartialConfigError{Err: err}
			}
			return err
		}
	}
	return nil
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
	models, err := listModels(ctx, cli, c.home)
	if err != nil {
		return nil, fmt.Errorf("listing GitHub Copilot models: %w", err)
	}
	if len(models) != 0 {
		c.loaded, c.cli, c.models = gen, cli, models
	}
	return models, nil
}

// withoutPrompt opens a session in dir for fn to use, and closes it. Copilot
// forgets a session without a prompt, except for its directory.
func withoutPrompt(ctx context.Context, cli, home, dir string, fn func(*acpexec.Client, acp.NewSessionResponse) error) error {
	client, err := acpexec.Start(ctx, acpexec.Options{Command: launchCommand(cli), Dir: dir, Env: childEnv(home)},
		acpexec.Handlers{Update: func(context.Context, acp.SessionNotification) error { return nil }})
	if err != nil {
		return err
	}
	defer client.Close()
	if err := checkVersion(ctx, client); err != nil {
		return err
	}
	created, err := client.NewSession(ctx, acp.NewSessionRequest{Cwd: dir, McpServers: []acp.McpServer{}})
	if errorCode(err) == codeAuthRequired {
		return errSignedOut
	}
	if err != nil {
		return err
	}
	defer func() {
		if _, err := client.CloseSession(ctx, acp.CloseSessionRequest{SessionId: created.SessionId}); err != nil {
			log.WithError(err).Debug("closing a GitHub Copilot session without a prompt")
		}
		_ = client.Close() // before removing what it may still write
		removeUnused(home, string(created.SessionId))
	}()
	return fn(client, created)
}

// listModels reads the options of a session in the Copilot home.
func listModels(ctx context.Context, cli, home string) (models []platforms.SessionModel, err error) {
	err = withoutPrompt(ctx, cli, home, home, func(client *acpexec.Client, created acp.NewSessionResponse) error {
		models, err = offeredModels(ctx, client, created)
		return err
	})
	return models, err
}

func offeredModels(ctx context.Context, client *acpexec.Client, created acp.NewSessionResponse) ([]platforms.SessionModel, error) {
	offered := option(created.ConfigOptions, modelOptionID)
	if offered == nil {
		return nil, nil
	}
	var models []platforms.SessionModel
	for _, value := range values(offered) {
		m := platforms.SessionModel{Provider: ID, ProviderName: platforms.DisplayName(ID), Model: string(value.Value),
			ModelName: value.Name, IsAvailable: enabled(value.Meta), IsProviderDefault: value.Value == offered.CurrentValue}
		if value.Description != nil && *value.Description != value.Name {
			m.Description = *value.Description
		}
		if m.IsAvailable {
			// Copilot only tells the levels of the selected model.
			set, err := client.SetConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{
				SessionId: created.SessionId, ConfigId: modelOptionID, Value: value.Value}})
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if effort := option(set.ConfigOptions, effortOptionID); err == nil && effort != nil {
				for _, level := range values(effort) {
					m.Reasoning = append(m.Reasoning, string(level.Value))
				}
			}
		}
		models = append(models, m)
	}
	return models, nil
}

func option(options []acp.SessionConfigOption, id acp.SessionConfigId) *acp.SessionConfigOptionSelect {
	for _, o := range options {
		if o.Select != nil && o.Select.Id == id {
			return o.Select
		}
	}
	return nil
}

func values(o *acp.SessionConfigOptionSelect) (out []acp.SessionConfigSelectOption) {
	if o.Options.Ungrouped != nil {
		return *o.Options.Ungrouped
	}
	if o.Options.Grouped != nil {
		for _, group := range *o.Options.Grouped {
			out = append(out, group.Options...)
		}
	}
	return out
}

// enabled reads whether the user's plan and policy allow a model. Copilot says
// nothing for a choice that always works, such as auto.
func enabled(meta acp.Meta) bool {
	state := ""
	_ = json.Unmarshal(meta["copilotEnablement"], &state)
	return state == "" || state == "enabled"
}

// removeUnused deletes the directory of a session that never got a record.
func removeUnused(home, id string) {
	dir := sessionDir(home, id)
	if !acpbackend.ValidID(id) {
		return
	}
	if _, err := os.Lstat(filepath.Join(dir, eventsFile)); !os.IsNotExist(err) {
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		log.WithError(err).Debug("removing an unused GitHub Copilot session")
	}
}
