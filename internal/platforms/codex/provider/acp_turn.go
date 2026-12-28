package codexprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
	"github.com/ocman/ocman/internal/providersupervisor"
)

func (a *acpExecution) send(ctx context.Context, id string, req platforms.SendMessageRequest) error {
	// The generic composer can fall through to SendMessage when ShellExec is
	// false. Never reinterpret its reserved !command syntax as an LLM prompt.
	if strings.HasPrefix(strings.TrimSpace(req.Message), "!") {
		return platforms.ErrUnsupported
	}
	input, err := acpInput(req)
	if err != nil {
		return providersupervisor.WithStatus(http.StatusBadRequest, err)
	}
	a.b.mu.Lock()
	s := a.b.sessionLocked(id)
	directory := s.dir
	a.b.mu.Unlock()
	if directory != "" {
		if err := a.checkConnectionProject(ctx, directory); err != nil {
			return err
		}
	}
	if !s.sendMu.TryLock() {
		return platforms.ErrBusy
	}
	defer s.sendMu.Unlock()
	a.b.mu.Lock()
	busy := s.running
	a.b.mu.Unlock()
	c, release, err := a.acquire(ctx, busy)
	if err != nil {
		return err
	}
	admitted := false
	defer func() {
		if !admitted {
			release()
		}
	}()
	if busy {
		return a.steer(ctx, c, id, input)
	}
	if err := a.resume(ctx, c, id); err != nil {
		return err
	}
	if err := a.configure(ctx, c, id, req); err != nil {
		return err
	}
	native, _, err := a.b.conn(ctx)
	if err != nil {
		return err
	}
	// Capture the preceding user's identity before admitting this prompt. Never
	// fabricate a user item ID that native ingestion cannot later confirm.
	turn := &acpTurn{items: map[string]*acpItem{}, started: now(), command: strings.HasPrefix(strings.TrimSpace(req.Message), "/")}
	a.mu.Lock()
	fresh := a.fresh[id]
	launch := a.install
	a.mu.Unlock()
	if !fresh {
		before, err := native.ListItems(ctx, id)
		if err != nil && !acpHistoryPending(err) {
			return err
		}
		for _, entry := range before {
			if entry.Item.Type == codexappserver.ItemUserMessage {
				turn.baseUser = entry.Item.ID
			}
		}
		turns, err := native.ListTurns(ctx, id, "notLoaded")
		if err != nil && !acpHistoryPending(err) {
			return err
		}
		if len(turns) > 0 {
			turn.baseTurn = turns[len(turns)-1].ID
		}
	}
	err = a.b.sup.BeginTurn(id, func() {
		a.b.mu.Lock()
		defer a.b.mu.Unlock()
		s.accepted++
		s.running, s.status, s.view = true, db.StatusBusy, nil
		turn.admission = s.accepted
		turn.conv = &Converter{SessionID: id, ProviderID: s.provider, ModelID: s.model}
		if fresh {
			turn.title = s.title
		}
	})
	if err != nil {
		return providersupervisor.WithStatus(http.StatusConflict, err)
	}
	a.mu.Lock()
	a.turns[id] = turn
	a.mu.Unlock()
	// The HTTP send acknowledges admission. The supervisor lifetime owns the
	// admitted prompt, not the short request deadline or browser connection.
	admitted = true
	go func() {
		response, err := a.run(c, id, input, turn)
		release()
		if a.b.ctx.Err() == nil {
			a.settle(id, turn, codexUpgradeTurnError(err, launch, a.b.opts.CLI), response == acp.StopReasonCancelled)
		}
	}()
	return nil
}

func (a *acpExecution) run(c *acpexec.Client, id string, input []acp.ContentBlock, turn *acpTurn) (acp.StopReason, error) {
	stopTitle := a.startTitleWrite(id, turn)
	response, err := c.Prompt(a.b.ctx, acp.PromptRequest{SessionId: acp.SessionId(id), Prompt: input})
	stopTitle()
	if a.b.ctx.Err() != nil {
		return "", a.b.ctx.Err() // supervisor shutdown never publishes a false completion
	}
	if !a.finishInteractions(id) {
		return "", a.b.ctx.Err()
	}
	a.awaitSeed(turn, err != nil || response.StopReason == acp.StopReasonCancelled)
	turn.mu.Lock()
	if turn.err != nil {
		err = turn.err
	}
	if err == nil {
		err = a.reconcile(a.b.ctx, id, turn, response.StopReason == acp.StopReasonCancelled)
	}
	materialized := turn.nativeID != "" || turn.userSeeded || err == nil
	turn.mu.Unlock()
	// Clear turn ownership and fresh status BEFORE settle() publishes idle so
	// an immediate follow-up SendMessage never observes stale a.fresh/a.turns.
	a.mu.Lock()
	if materialized {
		delete(a.fresh, id)
	}
	if a.turns[id] == turn {
		delete(a.turns, id)
	}
	a.mu.Unlock()
	return response.StopReason, err
}

// On disconnect the SDK releases the prompt waiter before all cancelled
// callbacks finish. Publish their resolutions before idle. It reports false
// when the supervisor is stopping.
func (a *acpExecution) finishInteractions(sessionID string) bool {
	for _, pr := range a.b.prompts.Find(func(pr *providersupervisor.Prompt) bool {
		return pr.SessionID == sessionID && pr.Deliver != nil
	}) {
		a.b.cancelPrompt(pr.ID)
	}
	return a.b.ctx.Err() == nil
}

func (a *acpExecution) cachedModels(ctx context.Context) ([]codexappserver.Model, error) {
	a.mu.Lock()
	if len(a.models) > 0 && time.Since(a.modelsAt) < modelCacheTTL {
		models := a.models
		a.mu.Unlock()
		return models, nil
	}
	a.mu.Unlock()
	native, _, err := a.b.conn(ctx)
	if err != nil {
		return nil, err
	}
	models, err := native.ListModels(ctx, false)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.models, a.modelsAt = models, time.Now()
	a.mu.Unlock()
	return models, nil
}

func (a *acpExecution) configure(ctx context.Context, c *acpexec.Client, id string, req platforms.SendMessageRequest) error {
	model := req.Model
	if _, slug, ok := strings.Cut(model, "/"); ok {
		model = slug
	}
	a.mu.Lock()
	prev := a.configured[id]
	a.mu.Unlock()
	if model != "" && model != prev.model {
		models, err := a.cachedModels(ctx)
		if err != nil {
			return err
		}
		choice := model
		for _, entry := range models {
			if entry.Model == model {
				choice = entry.ID
				break
			}
		}
		// Invalidate before mutating so an uncertain failure never leaves a stale cache.
		a.mu.Lock()
		if a.client == c {
			cfg := a.configured[id]
			cfg.model = ""
			a.configured[id] = cfg
		}
		a.mu.Unlock()
		if _, err := c.SetConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{SessionId: acp.SessionId(id), ConfigId: "model", Value: acp.SessionConfigValueId(choice)}}); err != nil {
			return err
		}
		a.mu.Lock()
		if a.client == c {
			cfg := a.configured[id]
			cfg.model = model
			a.configured[id] = cfg
		}
		a.mu.Unlock()
	}
	if req.Reasoning != "" && req.Reasoning != prev.reasoning {
		a.mu.Lock()
		if a.client == c {
			cfg := a.configured[id]
			cfg.reasoning = ""
			a.configured[id] = cfg
		}
		a.mu.Unlock()
		if _, err := c.SetConfigOption(ctx, acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{SessionId: acp.SessionId(id), ConfigId: "reasoning_effort", Value: acp.SessionConfigValueId(req.Reasoning)}}); err != nil {
			return err
		}
		a.mu.Lock()
		if a.client == c {
			cfg := a.configured[id]
			cfg.reasoning = req.Reasoning
			a.configured[id] = cfg
		}
		a.mu.Unlock()
	}
	if model != "" {
		a.b.mu.Lock()
		a.b.sessionLocked(id).model = model
		a.b.mu.Unlock()
	}
	return nil
}

func (a *acpExecution) steer(ctx context.Context, c *acpexec.Client, id string, input []acp.ContentBlock) error {
	var steering struct {
		Supported bool `json:"supported"`
	}
	if err := c.Info().Meta.Get("steering", &steering); err != nil || !steering.Supported {
		return platforms.ErrBusy
	}
	raw, err := c.CallExtension(ctx, "_session/steering", map[string]any{
		"sessionId": id, "prompt": input, "_meta": map[string]any{"steering": map[string]any{"idleBehavior": "promptRequired"}},
	})
	if err != nil {
		return err // uncertain delivery: never try session/prompt instead
	}
	var outcome struct {
		Outcome string `json:"outcome"`
	}
	if err := json.Unmarshal(raw, &outcome); err != nil {
		return err
	}
	if outcome.Outcome != "injected" {
		return fmt.Errorf("%w: Codex ACP steering returned %q", platforms.ErrBusy, outcome.Outcome)
	}
	return nil
}

func acpInput(req platforms.SendMessageRequest) ([]acp.ContentBlock, error) {
	var input []acp.ContentBlock
	for _, image := range req.Images {
		header, data, ok := strings.Cut(image.URL, ",")
		if !ok || !strings.HasPrefix(header, "data:image/") || !strings.HasSuffix(header, ";base64") {
			return nil, errors.New("ACP images must be base64 image data URLs")
		}
		mime := strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
		input = append(input, acp.ImageBlock(data, mime))
	}
	if strings.TrimSpace(req.Message) != "" {
		input = append(input, acp.TextBlock(req.Message))
	}
	if len(input) == 0 {
		return nil, errors.New("message is empty")
	}
	return input, nil
}
