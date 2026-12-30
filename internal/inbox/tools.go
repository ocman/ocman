package inbox

import (
	"context"
	"net/url"
	"strings"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	log "github.com/sirupsen/logrus"

	internalmcp "github.com/ocman/ocman/internal/mcp"

	"github.com/ocman/ocman/internal/state"
)

type inboxStore interface {
	CreateSessionInboxItem(context.Context, string, string, string, *state.InboxSession) (state.InboxItem, error)
	RecallInboxItem(context.Context, string) error
	ListInboxItems(context.Context) ([]state.InboxItem, error)
	GetInboxItem(context.Context, string) (state.InboxItem, bool, error)
}

type inboxSummary struct {
	ID        string              `json:"id"`
	Title     string              `json:"title"`
	Category  string              `json:"category"`
	Unread    bool                `json:"unread"`
	CreatedAt int64               `json:"created_at"`
	Session   *state.InboxSession `json:"session"`
}

func summarizeInboxItem(item state.InboxItem) inboxSummary {
	return inboxSummary{
		ID: item.ID, Title: item.Title, Category: item.Category,
		Unread: item.ReadAt == 0, CreatedAt: item.CreatedAt, Session: item.Session,
	}
}

const inboxToolName = "inbox"

type inboxTools struct {
	store      inboxStore
	instanceID func() string
}

func inboxServerTools(tools *inboxTools) []server.ServerTool {
	if tools == nil || tools.store == nil {
		return nil
	}
	return []server.ServerTool{{Tool: mcplib.NewTool(inboxToolName,
		mcplib.WithDescription("List, read, send, and recall owner-local Inbox items. List and get preserve unread state. Use the url returned by send as a clickable dashboard link. Use action help for schemas and examples."),
		mcplib.WithString("action", mcplib.Required()), mcplib.WithString("title"), mcplib.WithString("body"), mcplib.WithString("category", mcplib.Enum(state.InboxGeneral, state.InboxRoutine)), mcplib.WithString("item_id"),
		mcplib.WithString("session_id", mcplib.Description("Originating coding-agent session ID. Supply with platform when sending from a session.")), mcplib.WithString("platform")), Handler: tools.handle}}
}

func (t *inboxTools) handle(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	action, err := req.RequireString("action")
	if err != nil {
		return mcplib.NewToolResultError("action is required"), nil
	}
	switch action {
	case "help":
		categoryHelp := "general (default); routine is accepted but displayed in Primary; permission is reserved for live requests"
		summary := map[string]string{
			"id": "opaque item ID", "title": "item title", "category": "item category",
			"unread": "boolean", "created_at": "Unix timestamp in milliseconds",
			"session": "originating session with platform, sessionId, and optional title, or null",
		}
		return internalmcp.ToolResultJSON(map[string]any{
			"actions": []string{"help", "send", "recall", "list", "get"},
			"help":    map[string]any{"action": "Describes every available Inbox action.", "example": `{"action":"help"}`, "output_schema": "Inbox action documentation"},
			"send":    map[string]any{"required": []string{"title", "body"}, "optional": map[string]string{"category": categoryHelp, "session_id": "originating session ID; provide together with platform", "platform": "owner-local platform of the originating session"}, "action": "Sends an unread item to this ocman instance's Inbox. Include session_id and platform when sending from a coding-agent session.", "example": `{"action":"send","title":"Review complete","body":"The pull request is ready.","category":"general","session_id":"ses_1","platform":"opencode"}`, "output_schema": map[string]string{"id": "opaque item ID", "url": "root-relative dashboard link to the item"}},
			"recall":  map[string]any{"required": []string{"item_id"}, "action": "Recalls an item. Unknown and already recalled IDs succeed.", "example": `{"action":"recall","item_id":"opaque-id"}`, "output_schema": map[string]string{"status": "recalled"}},
			"list":    map[string]any{"action": "Lists active owner-local items newest first and preserves unread state.", "example": `{"action":"list"}`, "output_schema": map[string]any{"items": []any{summary}}},
			"get":     map[string]any{"required": []string{"item_id"}, "action": "Gets an active owner-local item by ID and preserves unread state.", "example": `{"action":"get","item_id":"opaque-id"}`, "output_schema": map[string]any{"item": summary, "body": "item content"}},
			"rules":   []string{"title and body must be nonblank", "item IDs are opaque and owner-local"},
			"errors":  []string{"action is required", "unknown action", "title is required", "body is required", "item_id is required", "inbox item not found", "inbox request failed"},
		}), nil
	case "list":
		items, err := t.store.ListInboxItems(ctx)
		if err != nil {
			return internalmcp.RequestFailed(ctx, inboxToolName, action, "inbox request failed", err, nil), nil
		}
		summaries := make([]inboxSummary, 0, len(items))
		for _, item := range items {
			summaries = append(summaries, summarizeInboxItem(item))
		}
		return internalmcp.ToolResultJSON(map[string]any{"items": summaries}), nil
	case "get":
		id := strings.TrimSpace(req.GetString("item_id", ""))
		if id == "" {
			return mcplib.NewToolResultError("item_id is required"), nil
		}
		item, found, err := t.store.GetInboxItem(ctx, id)
		if err != nil {
			return internalmcp.RequestFailed(ctx, inboxToolName, action, "inbox request failed", err, log.Fields{"item_id": id}), nil
		}
		if !found || item.ArchivedAt != 0 {
			return mcplib.NewToolResultError("inbox item not found"), nil
		}
		return internalmcp.ToolResultJSON(map[string]any{"item": summarizeInboxItem(item), "body": item.Body}), nil
	case "send":
		title, body := strings.TrimSpace(req.GetString("title", "")), strings.TrimSpace(req.GetString("body", ""))
		if title == "" {
			return mcplib.NewToolResultError("title is required"), nil
		}
		if body == "" {
			return mcplib.NewToolResultError("body is required"), nil
		}
		category := req.GetString("category", state.InboxGeneral)
		if category != state.InboxGeneral && category != state.InboxRoutine {
			return mcplib.NewToolResultError("category is invalid"), nil
		}
		// Routine run notices own the Routines category; agent-sent messages belong in Primary.
		if category == state.InboxRoutine {
			category = state.InboxGeneral
		}
		platform, sessionID := strings.TrimSpace(req.GetString("platform", "")), strings.TrimSpace(req.GetString("session_id", ""))
		if (platform == "") != (sessionID == "") {
			return mcplib.NewToolResultError("platform and session_id must be provided together"), nil
		}
		if strings.HasPrefix(platform, "r-") {
			return mcplib.NewToolResultError("platform must be owner-local"), nil
		}
		var session *state.InboxSession
		if sessionID != "" {
			session = &state.InboxSession{Platform: platform, SessionID: sessionID}
		}
		item, err := t.store.CreateSessionInboxItem(ctx, title, body, category, session)
		if err != nil {
			return internalmcp.RequestFailed(ctx, "inbox", action, "inbox request failed", err, log.Fields{"platform": platform, "session_id": sessionID}), nil
		}
		owner := "local"
		if t.instanceID != nil {
			if id := t.instanceID(); id != "" {
				owner = id
			}
		}
		return internalmcp.ToolResultJSON(map[string]string{"id": item.ID, "url": "/inbox?item=" + url.QueryEscape(owner+":"+item.ID)}), nil
	case "recall":
		id := strings.TrimSpace(req.GetString("item_id", ""))
		if id == "" {
			return mcplib.NewToolResultError("item_id is required"), nil
		}
		if err := t.store.RecallInboxItem(ctx, id); err != nil {
			return internalmcp.RequestFailed(ctx, "inbox", action, "inbox request failed", err, log.Fields{"item_id": id}), nil
		}
		return internalmcp.ToolResultJSON(map[string]string{"status": "recalled"}), nil
	default:
		return mcplib.NewToolResultError("unknown action"), nil
	}
}
