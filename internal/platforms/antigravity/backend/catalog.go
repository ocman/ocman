package backend

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"slices"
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

	catalogTimeout = 15 * time.Second
)

// ModelCatalog caches the model list reported by `agy models` so browsing the
// composer catalog never launches a supervisor or ACP session. The list lives
// as long as the catalog: until the process stops, the connection is rebuilt,
// or Invalidate (a connection check) drops it.
type ModelCatalog struct {
	mu     sync.Mutex
	cli    string
	models []platforms.SessionModel
	loaded bool
	gen    uint64 // bumped by Invalidate; stale refreshes are not stored
	flight singleflight.Group
	run    func(context.Context, string) ([]byte, error)
	joined func() // test seam: called after joining flight.DoChan
}

// DirectoryCatalog returns the cached Antigravity model catalog, loading it
// via `cli models` when unpopulated.
func (c *ModelCatalog) DirectoryCatalog(ctx context.Context, cli string) (*platforms.DirectoryCatalog, error) {
	models, err := c.list(ctx, cli)
	if err != nil {
		return nil, err
	}
	return directoryCatalog(models), nil
}

// list returns the raw `cli models` entries, one per model ID.
func (c *ModelCatalog) list(ctx context.Context, cli string) ([]platforms.SessionModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if models, ok := c.cached(cli); ok {
		return models, nil
	}
	c.mu.Lock()
	gen := c.gen
	c.mu.Unlock()
	// Keyed by generation so a read after Invalidate never joins an older run.
	ch := c.flight.DoChan(fmt.Sprintf("%d\x00%s", gen, cli), func() (any, error) {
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
		if c.gen == gen {
			c.cli, c.models, c.loaded = cli, models, true
		}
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
		return res.Val.([]platforms.SessionModel), nil
	}
}

// Invalidate drops the cached list so the next read runs `agy models` again,
// e.g. after the user signs in or switches account.
func (c *ModelCatalog) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	c.loaded, c.models = false, nil
}

func (c *ModelCatalog) cached(cli string) ([]platforms.SessionModel, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.loaded || c.cli != cli {
		return nil, false
	}
	return c.models, true
}

func (c *ModelCatalog) runList(ctx context.Context, cli string) ([]byte, error) {
	if c.run != nil {
		return c.run(ctx, cli)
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
	copied := GroupEfforts(models)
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

// efforts lists the reasoning levels Antigravity encodes in model IDs
// ("gemini-4-neon-high" / "Gemini 4 Neon (High)"), lowest first.
var efforts = []string{"minimal", "low", "medium", "high", "xhigh", "max"}

// defaultEffort is used when a grouped model is sent without a level.
const defaultEffort = "medium"

func effortRank(level string) int {
	for i, e := range efforts {
		if e == level {
			return i
		}
	}
	return -1
}

// splitEffort splits a per-effort catalog entry into its base model and
// level. Both the ID suffix and the display name's parenthesised suffix must
// name the same level, so "Orchestrator (Neon)" stays a model of its own.
func splitEffort(m platforms.SessionModel) (base, name, level string, ok bool) {
	base, level, ok = splitEffortID(m.Model)
	if !ok {
		return "", "", "", false
	}
	open := strings.LastIndex(m.ModelName, " (")
	if open <= 0 || !strings.HasSuffix(m.ModelName, ")") ||
		!strings.EqualFold(m.ModelName[open+2:len(m.ModelName)-1], level) {
		return "", "", "", false
	}
	return base, m.ModelName[:open], level, true
}

// splitEffortID splits "<base>-<level>" when level is a known effort.
func splitEffortID(id string) (base, level string, ok bool) {
	i := strings.LastIndexByte(id, '-')
	if i <= 0 || effortRank(id[i+1:]) < 0 {
		return "", "", false
	}
	return id[:i], id[i+1:], true
}

// GroupEfforts folds per-effort catalog entries into one model per base whose
// Reasoning lists the levels, ordered lowest first. The per-effort IDs stay
// as hidden entries so messages recorded under them still resolve a name.
func GroupEfforts(models []platforms.SessionModel) []platforms.SessionModel {
	out := make([]platforms.SessionModel, 0, len(models))
	index := map[string]int{}
	var hidden []platforms.SessionModel
	for _, m := range models {
		base, name, level, ok := splitEffort(m)
		if !ok {
			out = append(out, m)
			continue
		}
		hide := m
		hide.Hidden = true
		hidden = append(hidden, hide)
		if i, seen := index[base]; seen {
			out[i].Reasoning = append(out[i].Reasoning, level)
			continue
		}
		grouped := m
		grouped.Model, grouped.ModelName, grouped.Reasoning = base, name, []string{level}
		index[base] = len(out)
		out = append(out, grouped)
	}
	for _, i := range index {
		slices.SortFunc(out[i].Reasoning, func(a, b string) int { return effortRank(a) - effortRank(b) })
	}
	return append(out, hidden...)
}

// ResolveModel maps a composer selection to the model ID `agy` accepts. A
// level selects the per-effort ID of the base model; a grouped base sent
// without one uses the default level, or its lowest when that is missing.
// Models the catalog does not group pass through unchanged. The result is the
// bare model ID, without the "antigravity/" provider prefix.
func (c *ModelCatalog) ResolveModel(ctx context.Context, cli, model, level string) (string, error) {
	model = normalizeModel(model)
	if level != "" && effortRank(level) < 0 {
		return "", platforms.ErrUnsupported
	}
	if model == "" {
		if level != "" {
			return "", platforms.ErrUnsupported
		}
		return "", nil
	}
	if _, _, full := splitEffortID(model); full && level == "" {
		// Already a per-effort ID (resolved upstream or stored earlier).
		return model, nil
	}
	models, err := c.list(ctx, cli)
	if err != nil {
		if level != "" {
			return "", err
		}
		return model, nil
	}
	levels := map[string][]string{}
	for _, m := range GroupEfforts(models) {
		if !m.Hidden && len(m.Reasoning) > 0 {
			levels[m.Model] = m.Reasoning
		}
	}
	base := model
	if _, grouped := levels[base]; !grouped {
		// A stored per-effort ID ("…-high") re-targets to the chosen level.
		if b, _, ok := splitEffortID(model); ok && level != "" {
			base = b
		}
	}
	available, grouped := levels[base]
	switch {
	case !grouped && level == "":
		return model, nil
	case !grouped:
		return "", platforms.ErrUnsupported
	case level == "":
		level = available[0]
		if slices.Contains(available, defaultEffort) {
			level = defaultEffort
		}
	case !slices.Contains(available, level):
		return "", platforms.ErrUnsupported
	}
	return base + "-" + level, nil
}
