package prworkflow

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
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

const (
	linkedSessionsSQL = `SELECT session_id, number, COALESCE(json_extract(payload, '$.directory'), ''), COALESCE(json_extract(payload, '$.platform'), '')
	FROM session_pull_request WHERE host=? AND repo=?`
	linkedPageSQL = linkedSessionsSQL + ` AND number IN (SELECT value FROM json_each(?))`
)

// LocalLinkedSessions lists the sessions linked here to the given PRs of a
// repository, or to all of them when numbers is nil. Each names the platform it
// is active on now, which may belong to another machine or be empty.
func (m *Module) LocalLinkedSessions(ctx context.Context, host, repo string, numbers []int) ([]SessionLink, error) {
	if m.d.DB == nil {
		return []SessionLink{}, nil
	}
	query, args := linkedSessionsSQL, []any{host, repo}
	if numbers != nil {
		page, err := json.Marshal(numbers)
		if err != nil {
			return nil, err
		}
		query, args = linkedPageSQL, append(args, string(page))
	}
	links, err := m.scanSessionLinks(ctx, query, args)
	if err != nil {
		return nil, err
	}
	// Resolve platforms after the rows are closed: the lookups read the same database.
	current, err := m.currentPlatforms(ctx, links)
	if err != nil {
		return nil, err
	}
	result := make([]SessionLink, len(links))
	for i, l := range links {
		result[i] = SessionLink{Platform: current[i], SessionID: l.SessionID, Number: l.Number, Directory: l.Directory}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Number != result[j].Number {
			return result[i].Number < result[j].Number
		}
		return result[i].SessionID < result[j].SessionID
	})
	return result, nil
}

// scanSessionLinks reads only what a SessionLink needs, not the whole payload.
func (m *Module) scanSessionLinks(ctx context.Context, query string, args []any) ([]Link, error) {
	rows, err := m.d.DB.ReadOnlySQL().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var links []Link
	for rows.Next() {
		var l Link
		if err := rows.Scan(&l.SessionID, &l.Number, &l.Directory, &l.Platform); err != nil {
			return nil, err
		}
		links = append(links, l)
	}
	return links, rows.Err()
}

func (m *Module) localSessionLinks(ctx context.Context, platform, host, repo string) ([]SessionLink, error) {
	links, err := m.LocalLinkedSessions(ctx, host, repo, nil)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(links, func(l SessionLink) bool { return l.Platform != platform }), nil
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
