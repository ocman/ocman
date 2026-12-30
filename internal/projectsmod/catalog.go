package projectsmod

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/state"
)

// Catalog returns the final project identities exposed by the project list API.
func (m *Module) Catalog(ctx context.Context) ([]db.ProjectStats, error) {
	projects, err := m.List(ctx)
	if err != nil {
		return nil, err
	}
	return finalCatalog(projects).projects, nil
}

// Checkout membership stays private. HTTP clients receive only final identities.
type projectIdentity struct {
	Key        string `json:"key"`
	Directory  string `json:"directory"`
	RemoteID   string `json:"remoteId,omitempty"`
	RemoteName string `json:"remoteName,omitempty"`
	Platform   string `json:"platform,omitempty"`
}

type projectCheckout struct {
	Directory string `json:"directory"`
	RemoteID  string `json:"remoteId,omitempty"`
}

type projectCatalog struct {
	projects  []db.ProjectStats
	checkouts map[string]projectIdentity
}

func finalCatalog(checkouts []db.ProjectStats) projectCatalog {
	representatives := make(map[string]db.ProjectStats)
	byCheckout := make(map[string]db.ProjectStats, len(checkouts))
	for _, p := range checkouts {
		byCheckout[state.ProjectMergeKey(p.RemoteID, p.Directory)] = p
		// Private sources can contribute to a group but cannot represent one
		// without an explicit association or saved merge destination.
		if p.PrivatePlugin && p.AssociatedDirectory == "" {
			continue
		}
		previous, ok := representatives[p.ProjectKey]
		if !ok || (state.NormalizeRemoteID(previous.RemoteID) != state.LocalRemoteID && state.NormalizeRemoteID(p.RemoteID) == state.LocalRemoteID) {
			representative := p
			if p.AssociatedDirectory != "" {
				representative.Directory = p.AssociatedDirectory
			}
			representatives[p.ProjectKey] = representative
		}
	}
	for _, p := range checkouts {
		if p.MergedIntoDirectory == "" {
			continue
		}
		target := byCheckout[state.ProjectMergeKey(p.MergedIntoRemoteID, p.MergedIntoDirectory)]
		target.Directory, target.RemoteID, target.ProjectKey = p.MergedIntoDirectory, p.MergedIntoRemoteID, p.ProjectKey
		representatives[p.ProjectKey] = target
	}
	groups := make(map[string]*db.ProjectStats, len(representatives))
	index := make(map[string]projectIdentity, len(checkouts))
	for _, p := range checkouts {
		target, visible := representatives[p.ProjectKey]
		if !visible {
			continue
		}
		identity := projectIdentity{Key: p.ProjectKey, Directory: target.Directory, RemoteID: target.RemoteID, RemoteName: target.RemoteName, Platform: target.Platform}
		index[state.ProjectMergeKey(p.RemoteID, p.Directory)] = identity
		index[state.ProjectMergeKey(target.RemoteID, target.Directory)] = identity
		group, ok := groups[p.ProjectKey]
		if !ok {
			group = &db.ProjectStats{ProjectKey: p.ProjectKey, Directory: target.Directory, RemoteID: target.RemoteID, RemoteName: target.RemoteName, Platform: target.Platform, UpstreamKeys: target.UpstreamKeys, UpstreamOrigin: target.UpstreamOrigin, Archived: true}
			groups[p.ProjectKey] = group
		}
		group.SessionCount += p.SessionCount
		group.MessageCount += p.MessageCount
		group.TotalTokensIn += p.TotalTokensIn
		group.TotalTokensOut += p.TotalTokensOut
		group.TotalCost += p.TotalCost
		group.LastUsed = max(group.LastUsed, p.LastUsed)
		group.Archived = group.Archived && p.Archived
	}
	projects := make([]db.ProjectStats, 0, len(groups))
	for _, group := range groups {
		projects = append(projects, *group)
	}
	sort.Slice(projects, func(i, j int) bool {
		if projects[i].LastUsed != projects[j].LastUsed {
			return projects[i].LastUsed > projects[j].LastUsed
		}
		return projects[i].ProjectKey < projects[j].ProjectKey
	})
	return projectCatalog{projects: projects, checkouts: index}
}

func (c projectCatalog) resolve(checkout projectCheckout) projectIdentity {
	root := state.ProjectRootForDirectory(checkout.Directory)
	key := state.ProjectMergeKey(checkout.RemoteID, root)
	if project, ok := c.checkouts[key]; ok {
		return project
	}
	return projectIdentity{Key: key, Directory: root, RemoteID: checkout.RemoteID}
}

// DirectoryResolver returns a function mapping any local checkout directory
// (including managed worktrees and merged project sources) to its canonical
// project directory, using the same rules as POST /api/projects/resolve.
func (m *Module) DirectoryResolver(ctx context.Context) (func(directory string) string, error) {
	projects, err := m.List(ctx)
	if err != nil {
		return nil, err
	}
	catalog := finalCatalog(projects)
	return func(directory string) string {
		return catalog.resolve(projectCheckout{Directory: directory, RemoteID: "local"}).Directory
	}, nil
}

// RepositoryDirectories returns one machine's project directories that have a
// git remote for host/repo: active projects first, then the most recently used.
func (m *Module) RepositoryDirectories(ctx context.Context, remoteID, host, repo string) ([]string, error) {
	projects, err := m.list(ctx, false)
	if err != nil {
		return nil, err
	}
	// Project keys drop default ports and forge remotes keep them, so ports are
	// ignored here. Callers confirm a directory's remotes before using it.
	host, _, _ = strings.Cut(host, ":")
	var active, archived []string
	for _, p := range projects {
		if state.NormalizeRemoteID(p.RemoteID) != state.NormalizeRemoteID(remoteID) || !slices.ContainsFunc(p.UpstreamKeys, func(key string) bool {
			keyHost, keyRepo, _ := strings.Cut(key, "/")
			keyHost, _, _ = strings.Cut(keyHost, ":")
			return strings.EqualFold(keyHost, host) && strings.EqualFold(keyRepo, repo)
		}) {
			continue
		}
		if p.Archived {
			archived = append(archived, p.Directory)
		} else {
			active = append(active, p.Directory)
		}
	}
	return append(active, archived...), nil
}

func (m *Module) handleResolveIdentities(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Checkouts []projectCheckout `json:"checkouts"`
	}
	if !httpx.ReadJSON(w, r, httpx.MaxRequestBody, &req) {
		return
	}
	for _, checkout := range req.Checkouts {
		if strings.TrimSpace(checkout.Directory) == "" {
			http.Error(w, "directory is required", http.StatusBadRequest)
			return
		}
	}
	projects, err := m.List(r.Context())
	if err != nil {
		httpx.ServerError(w, "resolving projects", err)
		return
	}
	catalog := finalCatalog(projects)
	identities := make([]projectIdentity, 0, len(req.Checkouts))
	for _, checkout := range req.Checkouts {
		identities = append(identities, catalog.resolve(checkout))
	}
	httpx.WriteJSON(w, identities)
}
