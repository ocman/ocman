package github

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
)

type checkStateCount struct {
	State string
	Count int
}

// CheckSummaries reads the check counts of many commits, in any repositories,
// with one GraphQL request. Checks needs at least two requests per commit.
//
// Implements forge.CheckSummarizer.
func (c *Client) CheckSummaries(ctx context.Context, commits []forge.Commit) (map[forge.Commit]forge.CheckSummary, forge.RateLimit, error) {
	var params, fields strings.Builder
	variables, aliases := map[string]string{}, map[string]forge.Commit{}
	for i, commit := range commits {
		owner, name, ok := strings.Cut(commit.Repo, "/")
		// One malformed ID would make GitHub reject the whole query.
		if id, err := hex.DecodeString(commit.SHA); !ok || err != nil || len(id) != 20 {
			continue
		}
		fmt.Fprintf(&params, "$o%d:String!,$n%d:String!,$s%d:GitObjectID!,", i, i, i)
		fmt.Fprintf(&fields, " c%d:repository(owner:$o%d,name:$n%d){object(oid:$s%d){...checks}}", i, i, i, i)
		variables[fmt.Sprintf("o%d", i)], variables[fmt.Sprintf("n%d", i)], variables[fmt.Sprintf("s%d", i)] = owner, name, commit.SHA
		aliases[fmt.Sprintf("c%d", i)] = commit
	}
	summaries := map[forge.Commit]forge.CheckSummary{}
	if len(aliases) == 0 {
		return summaries, forge.RateLimit{}, nil
	}
	payload, err := json.Marshal(map[string]any{
		"query": "query(" + strings.TrimSuffix(params.String(), ",") + "){" + fields.String() + "}" +
			" fragment checks on Commit{statusCheckRollup{contexts(first:1){checkRunCountsByState{state count} statusContextCountsByState{state count}}}}",
		"variables": variables,
	})
	if err != nil {
		return nil, forge.RateLimit{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base()+"/graphql", bytes.NewReader(payload))
	if err != nil {
		return nil, forge.RateLimit{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	body, rl, status, err := forgehttp.Get(ctx, c.http, req)
	if err != nil {
		return nil, rl, err
	}
	if status != http.StatusOK {
		return nil, rl, forgehttp.UpstreamStatus(status, rl)
	}
	var result struct {
		Data map[string]*struct {
			Object *struct {
				StatusCheckRollup *struct {
					Contexts struct {
						CheckRunCountsByState      []checkStateCount
						StatusContextCountsByState []checkStateCount
					}
				}
			}
		}
		Errors []struct {
			Type, Message string
			Path          []any
		}
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, rl, fmt.Errorf("decoding github check summaries: %w", err)
	}
	for _, e := range result.Errors {
		if e.Type == "RATE_LIMITED" { // sent with status 200
			rl.Limited = true
			return nil, rl, forgehttp.UpstreamStatus(http.StatusTooManyRequests, rl)
		}
		if len(e.Path) == 0 {
			return nil, rl, fmt.Errorf("github graphql: %s", e.Message)
		}
		// An unreadable commit says nothing about the others. Its rollup is
		// null, which must not look like a commit without checks.
		if alias, ok := e.Path[0].(string); ok {
			delete(aliases, alias)
		}
	}
	for alias, commit := range aliases {
		repo := result.Data[alias]
		if repo == nil || repo.Object == nil {
			continue
		}
		var checks []forge.Check
		if rollup := repo.Object.StatusCheckRollup; rollup != nil {
			for _, n := range rollup.Contexts.CheckRunCountsByState {
				checks = appendChecks(checks, ghCheckRunCountState(n.State), n.Count)
			}
			for _, n := range rollup.Contexts.StatusContextCountsByState {
				state := ghStatusState(strings.ToLower(n.State))
				if n.State == "EXPECTED" { // required, but not reported yet
					state = forge.CIStatePending
				}
				checks = appendChecks(checks, state, n.Count)
			}
		}
		summaries[commit] = forge.Summarize(checks)
	}
	return summaries, rl, nil
}

func appendChecks(checks []forge.Check, state forge.CIState, count int) []forge.Check {
	for range count {
		checks = append(checks, forge.Check{State: state})
	}
	return checks
}

// ghCheckRunCountState maps GraphQL's CheckRunState, which merges the REST
// status and conclusion into one value.
func ghCheckRunCountState(state string) forge.CIState {
	switch state {
	case "QUEUED", "IN_PROGRESS", "PENDING", "WAITING":
		return forge.CIStatePending
	}
	return ghCheckRunState("completed", strings.ToLower(state))
}
