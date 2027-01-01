package sessionlifecycle

import (
	"context"
	"net/http"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
)

// HandlePrepareSession reads catalogs without launching an instance.
func (m *Module) HandlePrepareSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Target
		SelectedOnly bool `json:"selectedOnly"`
		PendingClone bool `json:"pendingClone"`
		// ModelsOnly answers a model picker from the cache, without agents,
		// commands or defaults. The list may be older than the account's own.
		ModelsOnly bool `json:"modelsOnly"`
	}
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) || !req.Validate(w) {
		return
	}
	if !req.ResolvePlatform(r.Context(), m, w, "") {
		return
	}
	if _, ok := m.draftOwner(w, req.Platform, req.Directory); !ok {
		return
	}
	sessions := m.d.Sessions()
	catalogReq := platforms.DirectoryCatalogRequest{Directory: req.Directory, ModelsOnly: req.PendingClone || req.ModelsOnly}
	if req.PendingClone {
		// The checkout does not exist yet. Ask the same owner for its
		// default-location catalog, without creating or opening the destination.
		catalogReq.Directory = ""
	}
	var catalog *platforms.DirectoryCatalog
	var platformID string
	var err error
	if req.ModelsOnly {
		catalog, platformID, err = m.cachedCatalog(r.Context(), sessions, req.Platform, catalogReq)
	} else {
		var store func(context.Context, string, string, *platforms.SessionModelsResponse)
		if m.d.StoreModels != nil {
			store = m.d.StoreModels()
		}
		catalog, platformID, err = sessions.DirectoryCatalog(r.Context(), req.Platform, catalogReq)
		if err == nil && catalog != nil && catalog.Models != nil && store != nil {
			store(r.Context(), platformID, catalogReq.Directory, catalog.Models)
		}
	}
	if err != nil {
		writeSessionError(w, "preparing session", err)
		return
	}
	if catalog == nil {
		catalog = &platforms.DirectoryCatalog{}
	}
	agents, commands, defaultAgent := catalog.Agents, catalog.Commands, catalog.DefaultAgent
	if req.PendingClone {
		agents, commands, defaultAgent = nil, nil, ""
	}
	if agents == nil {
		agents = []platforms.AgentCatalogEntry{}
	}
	if commands == nil {
		commands = []platforms.SlashCommandEntry{}
	}
	if catalog.Models == nil {
		catalog.Models = &platforms.SessionModelsResponse{Models: []platforms.SessionModel{}}
	}
	kind, err := m.catalogKind(r.Context(), platformID)
	if err != nil {
		writeSessionError(w, "resolving model namespace", err)
		return
	}
	if req.SelectedOnly {
		catalog.Models.Models = tagCatalogModels(kind, catalog.Models.Models)
	} else {
		catalog.Models.Models = m.machineModels(r.Context(), platformID, kind, catalogReq, catalog.Models.Models, m.cachedSibling)
	}
	if sessions != nil {
		for i := range catalog.Models.Models {
			catalog.Models.Models[i].CooldownUntil = nil
			if t := connectionCooldown(sessions, platformID, catalog.Models.Models[i].Provider); !t.IsZero() {
				catalog.Models.Models[i].CooldownUntil = &t
			}
		}
	}
	httpx.WriteJSON(w, map[string]any{
		"platform":            platformID,
		"agents":              agents,
		"commands":            commands,
		"models":              catalog.Models,
		"defaultAgent":        defaultAgent,
		"defaultModel":        platforms.QualifyModel(kind, catalog.DefaultModel),
		"projectDefaultModel": m.d.ProjectDefaultModel(r.Context(), req.Directory),
		"liveConnection":      catalog.LiveConnection,
		"additionalModels":    req.SelectedOnly && m.hasAdditionalModels(platformID, kind),
	})
}

// This is an in-memory eligibility check only. Availability probes belong to
// optional discovery, not the selected platform's preparation gate.
func (m *Module) hasAdditionalModels(selected string, kind platforms.ID) bool {
	if platforms.ID(selected).Base() != kind || m.d.Platforms == nil {
		return false
	}
	for _, p := range m.d.Platforms() {
		if p.ID() != platforms.ID(selected) && remoteIDForPlatform(string(p.ID())) == remoteIDForPlatform(selected) && p.Capabilities().Composer {
			return true
		}
	}
	return false
}

// MachineModels tags models from composer-capable platforms on the selected machine.
// own is the selected platform's catalog, which has already been loaded.
func (m *Module) MachineModels(ctx context.Context, selected, directory string, own []platforms.SessionModel) []platforms.SessionModel {
	kind, err := m.catalogKind(ctx, selected)
	if err != nil {
		return nil
	}
	return m.machineModels(ctx, selected, kind, platforms.DirectoryCatalogRequest{Directory: directory}, own, siblingModels)
}

func (m *Module) machineModels(ctx context.Context, selected string, kind platforms.ID, req platforms.DirectoryCatalogRequest, own []platforms.SessionModel, read siblingReader) []platforms.SessionModel {
	out := tagCatalogModels(kind, own)
	// A named connection's catalogue is account-specific. Do not merge a
	// sibling's models or use its credentials to broaden the selected account.
	if platforms.ID(selected).Base() != kind || m.d.Platforms == nil {
		return out
	}
	for _, p := range m.d.Platforms() {
		if p.ID() == platforms.ID(selected) || remoteIDForPlatform(string(p.ID())) != remoteIDForPlatform(selected) ||
			!p.Capabilities().Composer || !p.Available(ctx) {
			continue
		}
		models, err := read(ctx, p, req)
		if err != nil || models == nil {
			continue // another platform's catalog is optional
		}
		out = append(out, tagCatalogModels(p.ID(), models.Models)...)
	}
	return out
}

// siblingReader reads the models of another platform on the selected machine.
type siblingReader func(context.Context, platforms.Platform, platforms.DirectoryCatalogRequest) (*platforms.SessionModelsResponse, error)

func siblingModels(ctx context.Context, p platforms.Platform, req platforms.DirectoryCatalogRequest) (*platforms.SessionModelsResponse, error) {
	catalog, err := p.DirectoryCatalog(ctx, req)
	if err != nil || catalog == nil {
		return nil, err
	}
	return catalog.Models, nil
}

// cachedSibling serves pickers, which must not wait for every platform.
func (m *Module) cachedSibling(ctx context.Context, p platforms.Platform, req platforms.DirectoryCatalogRequest) (*platforms.SessionModelsResponse, error) {
	if m.d.PlatformKey == nil {
		return siblingModels(ctx, p, req)
	}
	return m.readModels(ctx, m.d.PlatformKey(p), req.Directory, func(ctx context.Context) (*platforms.SessionModelsResponse, error) {
		return siblingModels(ctx, p, req)
	})
}

// cachedCatalog holds only the selected platform's model list.
func (m *Module) cachedCatalog(ctx context.Context, sessions Sessions, platform string, req platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, string, error) {
	id, err := sessions.ResolvePlatformID(ctx, platform)
	if err != nil {
		return nil, "", err
	}
	models, err := m.readModels(ctx, id, req.Directory, func(ctx context.Context) (*platforms.SessionModelsResponse, error) {
		catalog, _, err := sessions.DirectoryCatalog(ctx, id, req)
		if err != nil || catalog == nil {
			return nil, err
		}
		return catalog.Models, nil
	})
	return &platforms.DirectoryCatalog{Models: models}, id, err
}

func (m *Module) readModels(ctx context.Context, platform, directory string, fetch func(context.Context) (*platforms.SessionModelsResponse, error)) (*platforms.SessionModelsResponse, error) {
	if m.d.ReadModels == nil {
		return fetch(ctx)
	}
	return m.d.ReadModels(ctx, platform, directory, fetch)
}

func tagCatalogModels(id platforms.ID, models []platforms.SessionModel) []platforms.SessionModel {
	base := id.Base()
	for i := range models {
		models[i].Platform, models[i].PlatformName = string(base), platforms.DisplayName(base)
	}
	return models
}
