package linkpreview

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

var notionPrefixedID = regexp.MustCompile(`^(.+-)?([1-9][0-9]*)$`)

type notionDataSource struct {
	Object     string `json:"object"`
	ID         string `json:"id"`
	InTrash    bool   `json:"in_trash"`
	Properties map[string]struct {
		Type     string `json:"type"`
		UniqueID struct {
			Prefix string `json:"prefix"`
		} `json:"unique_id"`
	} `json:"properties"`
}

func (s notionDataSource) idProperty(prefix string) string {
	for name, prop := range s.Properties {
		if prop.Type == "unique_id" && strings.EqualFold(prop.UniqueID.Prefix, prefix) {
			return name
		}
	}
	return ""
}

func (n Notion) lookupUniqueID(ctx context.Context, api *API, id string) ([]notionPage, error) {
	m := notionPrefixedID.FindStringSubmatch(id)
	if m == nil {
		return nil, nil
	}
	prefix := strings.TrimSuffix(m[1], "-")
	number, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return nil, nil
	}

	body := map[string]any{
		"filter":    map[string]string{"property": "object", "value": "data_source"},
		"page_size": 10,
	}
	var hits []notionPage
	seen := make(map[string]bool)
	// Each discovery page includes schemas. Bound both discovery and queries
	// within the preview service's existing timeout and rate-limit handling.
	remaining := 12
	for remaining > 0 {
		remaining--
		var res struct {
			Results    []notionDataSource `json:"results"`
			HasMore    bool               `json:"has_more"`
			NextCursor string             `json:"next_cursor"`
		}
		if err := api.JSON(ctx, http.MethodPost, n.base(), []string{"search"}, nil, body, &res); err != nil {
			return nil, err
		}
		for _, source := range res.Results {
			if remaining == 0 {
				return hits, nil
			}
			id := notionUUID(source.ID)
			if source.Object != "data_source" || source.InTrash || id == "" || seen[id] {
				continue
			}
			seen[id] = true
			if prop := source.idProperty(prefix); prop != "" {
				remaining--
				pages, err := n.queryUniqueID(ctx, api, id, prop, number)
				if err != nil {
					return nil, err
				}
				hits = append(hits, pages...)
			}
		}
		if !res.HasMore || res.NextCursor == "" || res.NextCursor == body["start_cursor"] {
			break
		}
		body["start_cursor"] = res.NextCursor
	}
	return hits, nil
}

func (n Notion) queryUniqueID(ctx context.Context, api *API, source, prop string, number int64) ([]notionPage, error) {
	body := map[string]any{
		"filter":      map[string]any{"property": prop, "unique_id": map[string]int64{"equals": number}},
		"result_type": "page",
		"page_size":   1, // The native ID is unique within this data source.
	}
	var res struct {
		Results []notionPage `json:"results"`
	}
	if err := api.JSON(ctx, http.MethodPost, n.base(), []string{"data_sources", source, "query"}, nil, body, &res); err != nil {
		var he *HTTPError
		if errors.As(err, &he) && he.Status == http.StatusNotFound {
			return nil, nil // The source may have been unshared since discovery.
		}
		return nil, err
	}
	var hits []notionPage
	for _, p := range res.Results {
		if !p.gone() && p.canonical() != "" {
			hits = append(hits, p)
		}
	}
	return hits, nil
}
