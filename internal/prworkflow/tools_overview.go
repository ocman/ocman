package prworkflow

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	log "github.com/sirupsen/logrus"

	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/state"
)

// overviewSteps lists the groups in page order, with the page's labels.
var overviewSteps = []struct {
	step  nextStep
	label string
}{
	{stepNeeds, "Needs you"}, {stepReady, "Ready to merge"}, {stepWaiting, "Waiting"}, {stepStale, "Stale"},
}

const (
	defaultOverviewLimit = 50
	maxOverviewLimit     = 500
)

type toolOverview struct {
	// Total and each group's Count include PRs left out by the limit.
	Total    int                 `json:"total"`
	Returned int                 `json:"returned"`
	Groups   []toolOverviewGroup `json:"groups"`
	// UnavailableMachines may have more PRs that could not be read.
	UnavailableMachines []toolOverviewMachine `json:"unavailableMachines"`
	Refreshing          bool                  `json:"refreshing"`
}

type toolOverviewGroup struct {
	Step         nextStep         `json:"step"`
	Label        string           `json:"label"`
	Count        int              `json:"count"`
	PullRequests []toolOverviewPR `json:"pullRequests"`
}

type toolOverviewPR struct {
	Number    int                   `json:"number"`
	Title     string                `json:"title"`
	State     string                `json:"state"`
	URL       string                `json:"url,omitempty"`
	Remote    compactRemote         `json:"remote"`
	UpdatedAt time.Time             `json:"updatedAt"`
	Mergeable *bool                 `json:"mergeable,omitempty"`
	Checks    *overviewChecks       `json:"checks,omitempty"`
	Sessions  []toolOverviewSession `json:"sessions"`
}

type toolOverviewSession struct {
	Platform  string `json:"platform"`
	SessionID string `json:"sessionId"`
	Title     string `json:"title,omitempty"`
	Directory string `json:"directory,omitempty"`
	RemoteID  string `json:"remoteId"`
	Machine   string `json:"machine,omitempty"`
	Watching  bool   `json:"watching"`
	Reachable bool   `json:"reachable"`
}

type toolOverviewMachine struct {
	Name string `json:"name"`
	// RemoteID is empty when it would address another machine.
	RemoteID string `json:"remoteId,omitempty"`
}

type overviewFilter struct {
	remoteID, host, repo string
	refresh              bool
	limit                int
}

// parseOverviewFilter rejects mistyped arguments, so a filter is never ignored.
func parseOverviewFilter(args map[string]any) (overviewFilter, error) {
	f := overviewFilter{limit: defaultOverviewLimit}
	for key, field := range map[string]*string{"remote_id": &f.remoteID, "host": &f.host, "repo": &f.repo} {
		if value, present := args[key]; present {
			text, ok := value.(string)
			if !ok {
				return f, fmt.Errorf("%s must be a string", key)
			}
			*field = strings.TrimSpace(text)
		}
	}
	if value, present := args["refresh"]; present {
		refresh, ok := value.(bool)
		if !ok {
			return f, fmt.Errorf("refresh must be a boolean")
		}
		f.refresh = refresh
	}
	if value, present := args["limit"]; present {
		limit, ok := value.(float64)
		if !ok || limit != math.Trunc(limit) || limit < 1 || limit > maxOverviewLimit {
			return f, fmt.Errorf("limit must be a whole number from 1 to %d", maxOverviewLimit)
		}
		f.limit = int(limit)
	}
	return f, nil
}

func (f overviewFilter) matches(p *overviewPR) bool {
	return (f.host == "" || strings.EqualFold(p.Remote.Host, f.host)) &&
		(f.repo == "" || strings.EqualFold(p.Remote.Repo, f.repo)) &&
		(f.remoteID == "" || slices.ContainsFunc(p.Sessions, func(s overviewSession) bool {
			return state.NormalizeRemoteID(s.RemoteID) == f.remoteID
		}))
}

// overviewTool answers the overview action from the same read as the page.
func (m *Module) overviewTool(ctx context.Context, req mcplib.CallToolRequest) *mcplib.CallToolResult {
	filter, err := parseOverviewFilter(req.GetArguments())
	if err != nil {
		return mcplib.NewToolResultError(err.Error())
	}
	if m.d.DB == nil {
		return mcplib.NewToolResultError("PR storage unavailable")
	}
	list, err := m.readOverview(ctx, filter.refresh)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			log.WithContext(ctx).WithError(err).Error("pull_requests tool: reading the overview failed")
		}
		return mcplib.NewToolResultError("could not load the pull request overview; retry later")
	}
	names, connected := map[string]string{}, map[string]bool{state.LocalRemoteID: true}
	for _, machine := range list.machines {
		if machine.ID != "" && !connected[machine.ID] {
			names[machine.ID], connected[machine.ID] = machine.AgentName, len(machine.Platforms) > 0
		}
	}
	// An explicit machine fails closed: an empty list would look complete.
	if filter.remoteID != "" && !connected[filter.remoteID] {
		return mcplib.NewToolResultError("remote_id is not a connected machine, so its pull requests cannot be listed; use the projects tool's machines action to check it")
	}
	result := toolOverview{UnavailableMachines: []toolOverviewMachine{}, Refreshing: list.refreshing}
	for _, machine := range list.unavailable {
		row := toolOverviewMachine{Name: machine.AgentName, RemoteID: machine.ID}
		if len(machine.Platforms) == 0 && connected[machine.ID] {
			row.RemoteID = "" // Refused as a duplicate of a connected machine.
		}
		if filter.remoteID == "" || row.RemoteID == filter.remoteID {
			result.UnavailableMachines = append(result.UnavailableMachines, row)
		}
	}
	for _, step := range overviewSteps {
		group := toolOverviewGroup{Step: step.step, Label: step.label, PullRequests: []toolOverviewPR{}}
		for _, p := range list.rows {
			if p.NextStep != step.step || !filter.matches(p) {
				continue
			}
			group.Count++
			// Groups come in page order, so a limit drops stale PRs first.
			if result.Returned < filter.limit {
				result.Returned++
				group.PullRequests = append(group.PullRequests, compactOverviewPR(p, names))
			}
		}
		result.Total += group.Count
		result.Groups = append(result.Groups, group)
	}
	return internalmcp.ToolResultJSON(result)
}

func compactOverviewPR(p *overviewPR, names map[string]string) toolOverviewPR {
	out := toolOverviewPR{Number: p.Number, Title: p.PR.Title, State: p.PR.Status, URL: p.PR.URL, Remote: compactRemote{Host: p.Remote.Host, Repo: p.Remote.Repo},
		UpdatedAt: p.PR.UpdatedAt, Mergeable: p.PR.Mergeable, Checks: p.Checks, Sessions: make([]toolOverviewSession, 0, len(p.Sessions))}
	for _, s := range p.Sessions {
		remoteID := state.NormalizeRemoteID(s.RemoteID)
		out.Sessions = append(out.Sessions, toolOverviewSession{Platform: s.Platform, SessionID: s.SessionID, Title: s.Title, Directory: s.Directory,
			RemoteID: remoteID, Machine: names[remoteID], Watching: s.Watching, Reachable: s.Reachable})
	}
	return out
}
