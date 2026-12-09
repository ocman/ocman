// Package inbox is the owner-local Inbox: items an agent, Factory or a
// pending permission raises for the user, listed across every connected
// machine. Items live in internal/state.
package inbox

import (
	"context"
	"maps"

	"time"

	mcplib "github.com/mark3labs/mcp-go/mcp"

	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

const (
	fanoutLimit = 8
	// remoteTimeout bounds one remote's answer so a slow machine cannot
	// hold the whole list.
	remoteTimeout         = 2 * time.Second
	reconcileInterval     = 30 * time.Second
	permissionCallTimeout = 5 * time.Second
)

// Remotes is the Inbox of every connected machine, "local" included.
type Remotes interface {
	InboxSources() []string
	InboxItems(ctx context.Context, source string) ([]state.InboxItem, error)
	ArchivedInboxItems(ctx context.Context, source string) ([]state.InboxItem, error)
	ProbeInboxItems(ctx context.Context, source string, archived bool) ([]state.InboxItem, error)
	PageInboxItems(ctx context.Context, source string, archived bool) ([]state.InboxItem, error)
	// ArchivedInboxPage reads up to limit archived items after before, most
	// recently archived first, and reports whether the owner has more.
	ArchivedInboxPage(ctx context.Context, source string, before *state.ArchiveCursor, limit int) ([]state.InboxItem, bool, error)
	// InboxItem reads one item by ID; found is false when the owner has none.
	InboxItem(ctx context.Context, source, id string) (item state.InboxItem, found bool, err error)
	MarkInboxItemRead(ctx context.Context, source, id string) error
	MarkInboxItemUnread(ctx context.Context, source, id string) error
	ArchiveInboxItems(ctx context.Context, source string, ids []string) error
}

type Deps struct {
	FactoryEnabled func(context.Context) bool
	InstanceID     func() string
	Store          *state.DB
	// Remotes is nil on a single-host install; the Inbox is then local only.
	Remotes func() Remotes
	// Platform finds the owning adapter and its exact registration key.
	Platform func(context.Context, platforms.ID, string) (platforms.Platform, platforms.ID, bool)
	// EnsurePending re-raises live prompts the server has not tracked yet.
	EnsurePending func(platforms.Platform, string, []platforms.LivePrompt)
	// SessionTitle is a local session's title, "" when unknown.
	SessionTitle func(ctx context.Context, sessionID string) string
	Broadcast    func(event string, data []byte)
}

type Module struct{ Deps }

var (
	_ module.Module       = (*Module)(nil)
	_ module.Runner       = (*Module)(nil)
	_ module.ToolProvider = (*Module)(nil)
	_ module.ToolFilter   = (*Module)(nil)
)

func NewModule(deps Deps) *Module { return &Module{deps} }

func (m *Module) Name() string { return "inbox" }

func (m *Module) Routes(r module.Router) {
	r.Handle("GET /api/inbox", m.handleInboxList)
	r.Handle("GET /api/inbox/item", m.handleInboxItem)
	r.Handle("POST /api/inbox/open", m.handleInboxRead)
	r.Handle("POST /api/inbox/unread", m.handleInboxRead)
	r.Handle("POST /api/inbox/pin", m.handleInboxPin)
	r.Handle("POST /api/inbox/archive", m.handleInboxArchive)
}

// Run reconciles permission items with the live prompts until ctx ends.
func (m *Module) Run(ctx context.Context) {
	defer module.StopSchedule(ctx, "inbox-reconcile")
	ticker := time.NewTicker(reconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			module.Scheduled(ctx, "inbox-reconcile", reconcileInterval, m.Reconcile)
		}
	}
}

func (m *Module) Tools() []mcpserver.ServerTool {
	return inboxServerTools(&inboxTools{store: m.Store, factoryEnabled: m.FactoryEnabled, instanceID: m.InstanceID})
}

// FilterTools drops the factory category from the inbox schema while
// Factory is disabled; send refuses it too.
func (m *Module) FilterTools(ctx context.Context, tools []mcplib.Tool) []mcplib.Tool {
	if m.FactoryEnabled == nil || m.FactoryEnabled(ctx) {
		return tools
	}
	visible := make([]mcplib.Tool, len(tools))
	for i, tool := range tools {
		if tool.Name == inboxToolName {
			tool.InputSchema.Properties = maps.Clone(tool.InputSchema.Properties)
			tool.InputSchema.Properties["category"] = map[string]any{"type": "string", "enum": []string{state.InboxGeneral, state.InboxRoutine}}
		}
		visible[i] = tool
	}
	return visible
}

func (m *Module) changed() {
	if m.Broadcast != nil {
		m.Broadcast("ocman.inbox.changed", []byte(`{}`))
	}
}
