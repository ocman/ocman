package prworkflow

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
)

// SessionLink is the public reverse index, without watch or prompt state.
type SessionLink struct {
	Platform  string `json:"platform"`
	SessionID string `json:"sessionId"`
	Number    int    `json:"number"`
	// Directory is empty from older owners.
	Directory string `json:"directory,omitempty"`
}

// LinkedSessions reads durable links without contacting the forge. Remote state
// stays on its owner; legacy hub links are included until their next migration.
func (m *Module) LinkedSessions(ctx context.Context, platform, host, repo string) ([]SessionLink, error) {
	links, err := m.localSessionLinks(ctx, platform, host, repo)
	if err != nil {
		return nil, err
	}
	owner, err := m.remote(Target{Platform: platform})
	if err != nil || owner == nil {
		return links, err
	}
	response, err := owner.PullRequestOperation(ctx, platforms.PullRequestRequest{
		Operation: "linked-sessions", Query: url.Values{"host": {host}, "repo": {repo}},
	})
	if err = responseError(response, err); err != nil {
		return nil, err
	}
	var remote []SessionLink
	if err := json.Unmarshal(response.Body, &remote); err != nil {
		return nil, err
	}
	for _, link := range remote {
		link.Platform = platform
		links = append(links, link)
	}
	type identity struct {
		sessionID string
		number    int
	}
	seen := make(map[identity]bool)
	result := []SessionLink{}
	for _, link := range links {
		if key := (identity{link.SessionID, link.Number}); !seen[key] {
			seen[key] = true
			result = append(result, link)
		}
	}
	return result, nil
}

func (m *Module) localSessionLinks(ctx context.Context, platform, host, repo string) ([]SessionLink, error) {
	result := []SessionLink{}
	if m.d.DB == nil {
		return result, nil
	}
	links, err := m.queryLinksOn(ctx, m.d.DB.ReadOnlySQL(), " WHERE host=? AND repo=?", host, repo)
	if err != nil {
		return nil, err
	}
	if links, err = m.onPlatform(ctx, links, platform); err != nil {
		return nil, err
	}
	sort.Slice(links, func(i, j int) bool {
		if links[i].Number != links[j].Number {
			return links[i].Number < links[j].Number
		}
		return links[i].SessionID < links[j].SessionID
	})
	for _, l := range links {
		result = append(result, SessionLink{Platform: platform, SessionID: l.SessionID, Number: l.Number, Directory: l.Directory})
	}
	return result, nil
}

func (m *Module) linkedSessionsOperation(w http.ResponseWriter, r *http.Request, platform string) {
	host, repo := r.URL.Query().Get("host"), r.URL.Query().Get("repo")
	if host == "" || repo == "" {
		http.Error(w, "host and repo are required", http.StatusBadRequest)
		return
	}
	links, err := m.localSessionLinks(r.Context(), platform, host, repo)
	if err != nil {
		httpx.Fail(w, "reading linked sessions", err, "Could not read linked sessions", http.StatusInternalServerError)
		return
	}
	httpx.WriteJSON(w, links)
}
