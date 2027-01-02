package server

import (
	"context"
	"fmt"
	"sort"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/projectforge"
)

func (s *Server) prLinkedSessions(ctx context.Context, owner, host, repo string, numbers []int) (map[int][]projectforge.SessionRef, error) {
	return s.readPRLinkedSessions(ctx, owner, host, repo, numbers, false)
}

func (s *Server) sidebarPRLinkedSessions(ctx context.Context, owner, host, repo string, numbers []int) (map[int][]projectforge.SessionRef, error) {
	return s.readPRLinkedSessions(ctx, owner, host, repo, numbers, true)
}

func (s *Server) cachedPRSidebarLinks(platform string) ([]platforms.PullRequestSidebarLink, platforms.PullRequestSidebarStatus) {
	p, registered := s.registry.Get(platforms.ID(platform))
	reader, ok := p.(platforms.PullRequestSidebarReader)
	if !registered || !ok {
		return nil, platforms.PRSidebarUnavailable
	}
	return reader.PullRequestSidebar()
}

// readPRLinkedSessions reads the sessions linked to a repository's PRs on owner.
// For this machine it reads only the given PRs, once for all its platforms. A
// remote owner may return links to other PRs too.
func (s *Server) readPRLinkedSessions(ctx context.Context, owner, host, repo string, numbers []int, sidebar bool) (map[int][]projectforge.SessionRef, error) {
	result := make(map[int][]projectforge.SessionRef)
	local := map[string]bool{}
	for _, p := range s.registry.Platforms() {
		key, ok := s.registry.KeyFor(p)
		if !ok {
			continue
		}
		remote, _ := platforms.SplitPlatformID(string(key))
		if remote == "" {
			if owner == "local" {
				local[string(key)] = true
			}
			continue
		}
		if remote != owner {
			continue
		}
		if sidebar {
			links, status := s.cachedPRSidebarLinks(string(key))
			if status != platforms.PRSidebarReady {
				return nil, fmt.Errorf("PR sidebar link snapshot unavailable for platform %q", key)
			}
			for _, link := range links {
				if link.Remote.Host == host && link.Remote.Repo == repo {
					result[link.Number] = append(result[link.Number], projectforge.SessionRef{Platform: string(key), SessionID: link.SessionID, Title: link.Title, Directory: link.Directory})
				}
			}
			continue
		}
		links, err := s.prWorkflowModule().LinkedSessions(ctx, string(key), host, repo)
		if err != nil {
			return nil, err
		}
		for _, link := range links {
			result[link.Number] = append(result[link.Number], projectforge.SessionRef{Platform: link.Platform, SessionID: link.SessionID, Directory: link.Directory})
		}
	}
	if len(local) > 0 {
		links, err := s.prWorkflowModule().LocalLinkedSessions(ctx, host, repo, numbers)
		if err != nil {
			return nil, err
		}
		for _, link := range links {
			if local[link.Platform] {
				result[link.Number] = append(result[link.Number], projectforge.SessionRef{Platform: link.Platform, SessionID: link.SessionID, Directory: link.Directory})
			}
		}
	}
	for _, refs := range result {
		sort.Slice(refs, func(i, j int) bool {
			if refs[i].Platform != refs[j].Platform {
				return refs[i].Platform < refs[j].Platform
			}
			return refs[i].SessionID < refs[j].SessionID
		})
	}
	return result, nil
}
