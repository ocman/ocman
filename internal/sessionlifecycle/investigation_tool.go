package sessionlifecycle

import (
	"context"
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"
	"unicode"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	log "github.com/sirupsen/logrus"
)

const maxInvestigationProblemBytes = 64 * 1024

func (m *Module) Tools() []server.ServerTool {
	if m.d.DB == nil || m.d.Projects == nil || m.d.InvestigationParent == nil || m.d.RecordDraftCreator == nil {
		return nil
	}
	return []server.ServerTool{{Tool: mcplib.NewTool("investigate_link",
		mcplib.WithDescription("Create an Investigate this link to a new conversation draft in an Ocman project. Nothing runs until the user reviews and sends the prefilled prompt. Include the returned markdown link in your reply."),
		mcplib.WithDestructiveHintAnnotation(false),
		mcplib.WithOpenWorldHintAnnotation(false),
		mcplib.WithString("problem", mcplib.Required(), mcplib.Description("A self-contained description of what to investigate, up to 64 KiB.")),
		mcplib.WithString("project", mcplib.Required(), mcplib.Description("Absolute directory of a known Ocman project.")),
		mcplib.WithString("parent_session_id", mcplib.Required(), mcplib.Description("Ocman session ID to link as the creator. With MCP caller context, use the calling session's Ocman or native ID.")),
		mcplib.WithString("platform", mcplib.Description("Optional destination platform or named connection ID. Use a compound ID to select a remote machine.")),
		mcplib.WithString("model", mcplib.Description("Optional editable model preset, as provider/model or a platform-prefixed model reference.")),
		mcplib.WithString("remote_id", mcplib.Description("Project machine ID, or local for this machine. Required if the directory matches more than one machine."))),
		Handler: m.investigateLink}}
}

func (m *Module) investigateLink(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	problem, err := req.RequireString("problem")
	if err != nil || strings.TrimSpace(problem) == "" {
		return mcplib.NewToolResultError("problem must be non-empty text"), nil
	}
	if len(problem) > maxInvestigationProblemBytes {
		return mcplib.NewToolResultError("problem must be at most 64 KiB"), nil
	}
	project, err := req.RequireString("project")
	if err != nil || !filepath.IsAbs(project) || strings.ContainsRune(project, 0) {
		return mcplib.NewToolResultError("project must be an absolute project directory"), nil
	}
	project = filepath.Clean(project)
	remoteID, err := req.RequireString("remote_id")
	if _, present := req.GetArguments()["remote_id"]; present && err != nil {
		return mcplib.NewToolResultError("remote_id must be a string"), nil
	}
	platform, err := req.RequireString("platform")
	if _, present := req.GetArguments()["platform"]; present && err != nil {
		return mcplib.NewToolResultError("platform must be a string"), nil
	}
	model, err := req.RequireString("model")
	if _, present := req.GetArguments()["model"]; present && err != nil {
		return mcplib.NewToolResultError("model must be a string"), nil
	}
	platform, model = strings.TrimSpace(platform), strings.TrimSpace(model)
	if model != "" {
		_, ref := platforms.SplitModel(model)
		provider, name, ok := strings.Cut(ref, "/")
		if !ok || provider == "" || name == "" || strings.ContainsRune(provider, ':') || strings.ContainsFunc(model, unicode.IsSpace) || strings.ContainsFunc(model, unicode.IsControl) {
			return mcplib.NewToolResultError("model must be provider/model"), nil
		}
	}
	if machine, _ := platforms.SplitPlatformID(platform); machine != "" {
		if remoteID != "" && remoteID != machine {
			return mcplib.NewToolResultError("platform does not belong to remote_id"), nil
		}
		remoteID = machine
	}
	parentID, err := req.RequireString("parent_session_id")
	if err != nil || parentID == "" || strings.TrimSpace(parentID) != parentID {
		return mcplib.NewToolResultError("parent_session_id is required"), nil
	}
	caller, err := internalmcp.SessionCallerFromRequest(req)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	projects, err := m.d.Projects(ctx)
	if err != nil {
		log.WithContext(ctx).WithError(err).Error("list projects for investigation link")
		return mcplib.NewToolResultError("could not load Ocman projects; retry later"), nil
	}
	owner := ""
	for _, candidate := range projects {
		if candidate.Directory != project {
			continue
		}
		id := candidate.RemoteID
		if id == "" {
			id = "local"
		}
		if remoteID != "" && remoteID != id {
			continue
		}
		if owner != "" && owner != id {
			return mcplib.NewToolResultError("project is on multiple machines; specify remote_id"), nil
		}
		owner = id
	}
	if owner == "" {
		return mcplib.NewToolResultError("project not found; check its directory and machine"), nil
	}
	if owner != "local" || platform != "" || model != "" {
		host, ok := m.d.Router().LookupRemote(owner)
		if !ok {
			return mcplib.NewToolResultError("project machine is not connected"), nil
		}
		if platform != "" || model != "" {
			platform, _, err = m.d.CreatePlatform(ctx, host, platform, model)
			if err != nil || !m.d.Sessions().KnownPlatform(platform) {
				return mcplib.NewToolResultError("platform or model does not match an available connection on the project machine"), nil
			}
			if model != "" {
				kind, err := m.catalogKind(ctx, platform)
				if err != nil {
					return mcplib.NewToolResultError("could not resolve the selected platform's model namespace"), nil
				}
				plain, err := platforms.ModelForConnection(platforms.ID(platform), kind, model)
				if err != nil {
					return mcplib.NewToolResultError("model does not belong to the selected platform"), nil
				}
				model = platforms.QualifyModel(kind, plain)
			}
		}
	}
	parent, err := m.d.InvestigationParent(ctx, parentID, project, caller)
	if err != nil || parent.Platform == "" || parent.SessionID == "" {
		return mcplib.NewToolResultError("parent_session_id could not be resolved or conflicts with MCP caller context; verify the session ID"), nil
	}

	// Start with literal text so a problem beginning with / or ! is never a
	// composer command. Keep the prompt in the draft, not in the URL.
	metadata, err := json.Marshal(investigationDraft{
		Target: Target{Directory: project, RemoteID: owner, Platform: platform},
		Text:   "Investigate this problem and report your findings before making changes:\n\n" + problem,
		Model:  model,
	})
	if err != nil {
		return mcplib.NewToolResultError("could not encode the investigation draft"), nil
	}
	id, err := (draftStore{m.d.DB}).create(ctx, metadata, parent)
	if err != nil {
		log.WithContext(ctx).WithField("session_id", id).WithError(err).Error("save investigation draft")
		return mcplib.NewToolResultError("could not save the investigation draft; retry later"), nil
	}
	query := url.Values{"dir": {project}, "draftId": {id}}
	if owner != "local" {
		query.Set("remoteId", owner)
	}
	if platform != "" {
		query.Set("platform", platform)
	}
	m.draftChanged()
	link := "/session/" + id + "?" + query.Encode()
	return internalmcp.ToolResultJSON(map[string]string{"url": link, "markdown": "[Investigate this](" + link + ")"}), nil
}

type investigationDraft struct {
	Target
	Text  string `json:"text"`
	Model string `json:"model,omitempty"`
}
