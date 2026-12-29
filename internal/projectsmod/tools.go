package projectsmod

import (
	"context"
	"math"
	"path"
	"slices"
	"strings"
	"time"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/state"
)

const (
	defaultLookupLimit = 50
	maxLookupLimit     = 500
)

// Machine status values. An unconnected remote otherwise reports its
// connection health, such as auth-failed or duplicate-identity.
const (
	MachineConnected = "connected"
	MachineOffline   = "offline"
	MachineDisabled  = "disabled"
	// machineProjectsPending marks a connected machine without an inventory.
	machineProjectsPending = "projects-not-loaded"
)

// Machine is this machine or one configured remote as agents see it. It must
// never carry an address, token or other connection detail.
type Machine struct {
	Name string `json:"name"`
	// RemoteID is empty when no identifier can address this machine.
	RemoteID  string `json:"remote_id,omitempty"`
	Connected bool   `json:"connected"`
	Status    string `json:"status"`
	// ProjectsLoaded is false until a connected remote reported its projects.
	ProjectsLoaded bool `json:"-"`
}

// MachinePlatform is a platform connection a machine serves. ID is the exact
// value other tools accept as platform.
type MachinePlatform struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Available bool   `json:"available"`
}

type machineView struct {
	Machine
	Platforms []MachinePlatform `json:"platforms"`
}

// projectLocation is one project on one machine. Rows sharing a ProjectID are
// the same project on several machines or in several directories.
type projectLocation struct {
	Name         string `json:"name"`
	ProjectID    string `json:"project_id"`
	Directory    string `json:"directory"`
	RemoteID     string `json:"remote_id"`
	Machine      string `json:"machine"`
	LastActivity string `json:"last_activity,omitempty"`
	Archived     bool   `json:"archived,omitempty"`

	lastUsed int64
	aliases  []string // repositories and merged directories a query also matches
}

type unavailableMachine struct {
	Name     string `json:"name"`
	RemoteID string `json:"remote_id,omitempty"`
	Status   string `json:"status"`
}

type projectListResult struct {
	Projects []projectLocation `json:"projects"`
	// Total counts matches before the limit.
	Total int `json:"total"`
	// UnavailableMachines may hold more matches that could not be read.
	UnavailableMachines []unavailableMachine `json:"unavailable_machines,omitempty"`
}

// Tools contributes the read-only projects lookup.
func (m *Module) Tools() []server.ServerTool {
	if m.d.Store == nil || m.d.Machines == nil || m.d.Platforms == nil {
		return nil
	}
	return []server.ServerTool{{Tool: mcplib.NewTool("projects",
		mcplib.WithDescription("Find projects and machines, and the identifiers other ocman tools need. Action list returns each project's absolute directory, project ID and owning machine's remote_id; action machines returns this machine and every configured remote with its connection status and exact platform IDs. Read-only. Use action help for inputs and examples."),
		mcplib.WithReadOnlyHintAnnotation(true),
		mcplib.WithDestructiveHintAnnotation(false),
		mcplib.WithOpenWorldHintAnnotation(false),
		mcplib.WithString("action", mcplib.Required(), mcplib.Enum("help", "list", "machines")),
		mcplib.WithString("query", mcplib.Description("list: case-insensitive text matched against name, project ID, directory, repository and machine name.")),
		mcplib.WithString("remote_id", mcplib.Description("list: only this machine's projects; local means this machine. Fails if the machine is not connected.")),
		mcplib.WithBoolean("include_archived", mcplib.Description("list: also return archived projects. Default false.")),
		mcplib.WithNumber("limit", mcplib.Description("list: maximum rows, 1-500. Default 50."))),
		Handler: m.handleTool}}
}

func (m *Module) handleTool(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	action, err := req.RequireString("action")
	if err != nil {
		return mcplib.NewToolResultError("action is required"), nil
	}
	switch action {
	case "help":
		return internalmcp.ToolResultJSON(lookupHelp()), nil
	case "list":
		return m.toolList(ctx, req), nil
	case "machines":
		return m.toolMachines(ctx), nil
	}
	return mcplib.NewToolResultError("unknown action; use help, list or machines"), nil
}

type lookupFilter struct {
	query, remoteID string
	archived        bool
	limit           int
}

// parseLookupFilter rejects mistyped arguments, so a filter is never ignored.
func parseLookupFilter(args map[string]any) (lookupFilter, string) {
	f := lookupFilter{limit: defaultLookupLimit}
	for name, field := range map[string]*string{"query": &f.query, "remote_id": &f.remoteID} {
		if value, present := args[name]; present {
			text, ok := value.(string)
			if !ok {
				return f, name + " must be a string"
			}
			*field = strings.TrimSpace(text)
		}
	}
	if value, present := args["include_archived"]; present {
		archived, ok := value.(bool)
		if !ok {
			return f, "include_archived must be a boolean"
		}
		f.archived = archived
	}
	if value, present := args["limit"]; present {
		limit, ok := value.(float64)
		if !ok || limit != math.Trunc(limit) || limit < 1 || limit > maxLookupLimit {
			return f, "limit must be a whole number from 1 to 500"
		}
		f.limit = int(limit)
	}
	return f, ""
}

func (m *Module) toolList(ctx context.Context, req mcplib.CallToolRequest) *mcplib.CallToolResult {
	filter, problem := parseLookupFilter(req.GetArguments())
	if problem != "" {
		return mcplib.NewToolResultError(problem)
	}
	before, err := m.d.Machines(ctx)
	if err != nil {
		return lookupFailed(ctx, "machines", err)
	}
	projects, err := m.list(ctx, false)
	if err != nil {
		return lookupFailed(ctx, "projects", err)
	}
	merges, err := m.d.Store.ProjectMerges(ctx)
	if err != nil {
		return lookupFailed(ctx, "projects", err)
	}
	// A machine that connected or dropped while the projects were read may be
	// missing from them, so only one loaded both before and after counts.
	machines, err := m.d.Machines(ctx)
	if err != nil {
		return lookupFailed(ctx, "machines", err)
	}
	loaded := map[string]bool{}
	for _, machine := range before {
		loaded[machine.RemoteID] = loaded[machine.RemoteID] || machine.Connected && machine.ProjectsLoaded
	}
	result := projectListResult{Projects: []projectLocation{}}
	names, connected := map[string]string{}, map[string]bool{}
	for _, machine := range machines {
		if machine.RemoteID != "" {
			names[machine.RemoteID] = machine.Name
			connected[machine.RemoteID] = machine.Connected
		}
		if machine.Connected && machine.ProjectsLoaded && loaded[machine.RemoteID] {
			continue
		}
		status := machine.Status
		if machine.Connected {
			status = machineProjectsPending
		}
		result.UnavailableMachines = append(result.UnavailableMachines, unavailableMachine{machine.Name, machine.RemoteID, status})
	}
	if filter.remoteID != "" {
		if online, known := connected[filter.remoteID]; !known {
			return mcplib.NewToolResultError("unknown remote_id; use action machines to list machine IDs")
		} else if !online {
			return mcplib.NewToolResultError("machine is not connected, so its projects cannot be listed; use action machines to check its status")
		}
		// Only the requested machine can hide matches.
		result.UnavailableMachines = slices.DeleteFunc(result.UnavailableMachines, func(machine unavailableMachine) bool { return machine.RemoteID != filter.remoteID })
	}
	for _, row := range projectLocations(projects, merges) {
		// A dropped machine's cached projects can outlive its connection.
		if !connected[row.RemoteID] {
			continue
		}
		row.Machine = names[row.RemoteID]
		if row.matches(filter) {
			result.Projects = append(result.Projects, row)
		}
	}
	result.Total = len(result.Projects)
	result.Projects = result.Projects[:min(filter.limit, result.Total)]
	return internalmcp.ToolResultJSON(result)
}

func (p projectLocation) matches(f lookupFilter) bool {
	if (p.Archived && !f.archived) || (f.remoteID != "" && p.RemoteID != f.remoteID) {
		return false
	}
	query := strings.ToLower(f.query)
	return slices.ContainsFunc(append([]string{p.Name, p.ProjectID, p.Directory, p.Machine}, p.aliases...), func(text string) bool {
		return strings.Contains(strings.ToLower(text), query)
	})
}

// projectLocations turns checkouts into one row per machine and directory,
// newest first. Like the dashboard, it hides private plugin copies that no
// project claims, and a project is archived only when all its checkouts are. A
// directory merged into another on its machine is part of that one's row.
func projectLocations(checkouts []db.ProjectStats, merges state.ProjectMerges) []projectLocation {
	active := map[string]bool{}
	for _, p := range checkouts {
		if !p.Archived {
			active[p.ProjectKey] = true
		}
	}
	type location struct{ remoteID, directory string }
	index := map[location]int{}
	rows := []projectLocation{}
	for _, p := range checkouts {
		if p.PrivatePlugin && p.AssociatedDirectory == "" {
			continue
		}
		at := location{state.NormalizeRemoteID(p.RemoteID), p.Directory}
		if p.AssociatedDirectory != "" {
			at.directory = p.AssociatedDirectory
		}
		source := at.directory
		at.directory = merges.Directory(at.remoteID, source)
		i, seen := index[at]
		if !seen {
			i = len(rows)
			index[at] = i
			rows = append(rows, projectLocation{Name: path.Base(at.directory), ProjectID: p.ProjectKey, Directory: at.directory, RemoteID: at.remoteID, Archived: !active[p.ProjectKey]})
		}
		rows[i].lastUsed = max(rows[i].lastUsed, p.LastUsed)
		rows[i].aliases = append(append(rows[i].aliases, p.UpstreamKeys...), source)
	}
	for i := range rows {
		if rows[i].lastUsed > 0 {
			rows[i].LastActivity = time.UnixMilli(rows[i].lastUsed).UTC().Format(time.RFC3339)
		}
	}
	slices.SortStableFunc(rows, func(a, b projectLocation) int {
		switch {
		case a.lastUsed != b.lastUsed:
			if a.lastUsed > b.lastUsed {
				return -1
			}
			return 1
		case a.RemoteID != b.RemoteID:
			return strings.Compare(a.RemoteID, b.RemoteID)
		}
		return strings.Compare(a.Directory, b.Directory)
	})
	return rows
}

func (m *Module) toolMachines(ctx context.Context) *mcplib.CallToolResult {
	machines, err := m.d.Machines(ctx)
	if err != nil {
		return lookupFailed(ctx, "machines", err)
	}
	views := make([]machineView, 0, len(machines))
	for _, machine := range machines {
		view := machineView{Machine: machine, Platforms: []MachinePlatform{}}
		if machine.Connected {
			served, err := m.d.Platforms(ctx, machine.RemoteID)
			if err != nil {
				return lookupFailed(ctx, "platforms", err)
			}
			view.Platforms = append(view.Platforms, served...)
		}
		views = append(views, view)
	}
	return internalmcp.ToolResultJSON(map[string]any{"machines": views})
}

func lookupFailed(ctx context.Context, what string, err error) *mcplib.CallToolResult {
	log.WithContext(ctx).WithError(err).WithField("lookup", what).Error("projects tool: read failed")
	return mcplib.NewToolResultError("could not load " + what + "; retry later")
}

func lookupHelp() map[string]any {
	return map[string]any{
		"actions": []string{"help", "list", "machines"},
		"help":    map[string]any{"action": "Describes the actions, inputs and outputs.", "example": `{"action":"help"}`},
		"list": map[string]any{
			"action":        "Lists projects by last activity, newest first, one row per machine and directory. Rows with the same project_id are one project. Worktrees are folded into their repository root, and a merged project into the one it was merged into on the same machine.",
			"required":      []string{},
			"optional":      []string{"query", "remote_id", "include_archived", "limit"},
			"example":       `{"action":"list","query":"ocman","remote_id":"local"}`,
			"output_schema": "{projects: [{name, project_id, directory, remote_id, machine, last_activity, archived}], total, unavailable_machines: [{name, remote_id, status}]}",
		},
		"machines": map[string]any{
			"action":        "Lists this machine first, then every configured remote, including offline and disabled ones.",
			"required":      []string{},
			"optional":      []string{},
			"example":       `{"action":"machines"}`,
			"output_schema": "{machines: [{name, remote_id, connected, status, platforms: [{id, name, kind, available}]}]}",
		},
		"identifiers": map[string]string{
			"directory":      "Pass as directory, or as project for investigate_link. It exists only on the machine named by the row's remote_id.",
			"remote_id":      "Pass unchanged as remote_id; local is this machine.",
			"platforms[].id": "Pass unchanged as platform. Use an entry from the machine that owns the directory, with available true.",
			"project_id":     "Shows which rows are one project. To target a checkout, pass its directory and remote_id instead.",
		},
		"rules": []string{
			"total counts matches before limit; narrow query or raise limit when it exceeds the rows returned",
			"unavailable_machines could not be searched, so a missing project may live there; do not use another machine instead",
			"a machine without remote_id cannot be addressed until it connects under its own identity",
			"platforms are listed only for connected machines",
		},
		"limits": map[string]int{"default": defaultLookupLimit, "maximum": maxLookupLimit},
		"errors": []string{"action is required", "unknown action", "invalid argument type or limit", "unknown remote_id", "machine is not connected", "could not load projects, machines or platforms"},
	}
}
