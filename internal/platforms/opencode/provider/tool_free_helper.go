package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/opencode/apiv2"
)

const helperCleanupTimeout = 3 * time.Second

func helperSessionID(id string) (string, error) {
	suffix, ok := platforms.HelperIDSuffix(id)
	if !ok {
		return "", errors.New("invalid helper ID")
	}
	return ocv2.HelperSessionPrefix + suffix, nil
}

// RunToolFreeHelper answers one prompt in a temporary session on the instance
// at port. The session is created with every permission denied. OpenCode v2
// applies session rules after the agent's, removes wholly denied tools
// (built-in, MCP and plugin) from the turn and refuses calls to tools that are
// not in it. The server must return the stored rules before the prompt is sent;
// older servers don't, so they are refused.
func (h *httpState) RunToolFreeHelper(ctx context.Context, port string, req platforms.ToolFreeHelperRequest) (_ *platforms.ToolFreeHelperResult, err error) {
	id, err := helperSessionID(req.ID)
	if err != nil {
		return nil, err
	}
	create := map[string]any{
		"id": id, "title": "ocman side question", "directory": req.Directory, "permission": helperDenyAll,
	}
	prompt := map[string]any{"parts": []map[string]string{{"type": "text", "text": req.System + "\n\n" + req.Prompt}}}
	if req.Model != "" {
		provider, model, ok := strings.Cut(req.Model, "/")
		if !ok || provider == "" || model == "" {
			return nil, fmt.Errorf("invalid model %q", req.Model)
		}
		ref := map[string]string{"providerID": provider, "modelID": model}
		create["model"], prompt["model"] = ref, ref
	}
	query := "?directory=" + url.QueryEscape(req.Directory)
	path := "/session/" + url.PathEscape(id)
	// The ID is known up front, so this also covers a lost create response.
	defer func() {
		if cleanErr := h.CleanToolFreeHelper(context.WithoutCancel(ctx), port, req.ID); cleanErr != nil {
			err = errors.Join(err, platforms.ErrHelperNotCleaned, cleanErr)
		}
	}()
	payload, err := json.Marshal(create)
	if err != nil {
		return nil, err
	}
	created, err := h.postJSONReturningLLM(ctx, port, "/session"+query, payload)
	if err != nil {
		return nil, fmt.Errorf("creating helper session: %w", err)
	}
	var session struct {
		ID         string              `json:"id"`
		Permission []map[string]string `json:"permission"`
	}
	if err := json.Unmarshal(created, &session); err != nil {
		return nil, fmt.Errorf("creating helper session: %w", err)
	}
	if session.ID != id || !deniesEverything(session.Permission) {
		return nil, fmt.Errorf("this OpenCode version can't guarantee a helper without tools: %w", platforms.ErrUnsupported)
	}
	if payload, err = json.Marshal(prompt); err != nil {
		return nil, err
	}
	_, askErr := h.postJSONReturningLLM(ctx, port, path+"/message"+query, payload)
	// Read the session even after a failure or a stop: its tokens were spent.
	// The stop has its own deadline, so a stuck one still leaves time to read.
	if askErr != nil {
		stop, cancelStop := context.WithTimeout(context.WithoutCancel(ctx), helperCleanupTimeout)
		_ = h.postJSON(stop, port, path+"/abort", nil)
		cancelStop()
	}
	read, cancel := context.WithTimeout(context.WithoutCancel(ctx), helperCleanupTimeout)
	defer cancel()
	raw, err := h.getJSON(read, port, path+"/message"+query)
	if err != nil {
		return nil, errors.Join(askErr, fmt.Errorf("reading helper session: %w", err))
	}
	result, err := parseHelperMessages(raw)
	if askErr != nil {
		err = fmt.Errorf("asking helper session: %w", askErr)
		if result != nil {
			result.Text = ""
		}
	}
	return result, err
}

// deniesEverything checks the rules the server stored, not the ones ocman sent.
// The match is exact: a rule after the denial could allow a tool again.
func deniesEverything(rules []map[string]string) bool {
	return slices.EqualFunc(rules, helperDenyAll, maps.Equal)
}

// CleanToolFreeHelper stops and deletes the helper's session. Each step has its
// own deadline, so a stuck stop still leaves time to delete.
func (h *httpState) CleanToolFreeHelper(ctx context.Context, port, helperID string) error {
	id, err := helperSessionID(helperID)
	if err != nil {
		return err
	}
	path := "/session/" + url.PathEscape(id)
	stop, cancelStop := context.WithTimeout(ctx, helperCleanupTimeout)
	_ = h.postJSON(stop, port, path+"/abort", nil) // a finished or missing session has nothing to stop
	cancelStop()
	remove, cancelRemove := context.WithTimeout(ctx, helperCleanupTimeout)
	defer cancelRemove()
	if _, err := h.requestJSON(remove, http.MethodDelete, port, path, nil); err != nil {
		var upstream *platforms.UpstreamError
		if errors.As(err, &upstream) && upstream.Status == http.StatusNotFound {
			return nil
		}
		return fmt.Errorf("deleting helper session: %w", err)
	}
	return nil
}

type helperMessage struct {
	Info struct {
		Role       string  `json:"role"`
		ProviderID string  `json:"providerID"`
		ModelID    string  `json:"modelID"`
		Cost       float64 `json:"cost"`
		Tokens     struct {
			Input     int64 `json:"input"`
			Output    int64 `json:"output"`
			Reasoning int64 `json:"reasoning"`
			Cache     struct {
				Read  int64 `json:"read"`
				Write int64 `json:"write"`
			} `json:"cache"`
		} `json:"tokens"`
		Error *struct {
			Name string `json:"name"`
			Data struct {
				Message string `json:"message"`
			} `json:"data"`
		} `json:"error"`
	} `json:"info"`
	Parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"parts"`
}

// parseHelperMessages takes the last reply as the answer. OpenCode offers the
// helper no tools, so any tool call in the transcript means that guarantee is
// in doubt and the answer is discarded, even if the call reports an error.
func parseHelperMessages(raw []byte) (*platforms.ToolFreeHelperResult, error) {
	var messages []helperMessage
	if err := json.Unmarshal(raw, &messages); err != nil {
		return nil, fmt.Errorf("reading helper session: %w", err)
	}
	result := &platforms.ToolFreeHelperResult{}
	usage := map[string]int{}
	var failure error
	toolUsed := false
	for _, m := range messages {
		if m.Info.Role != "assistant" {
			continue
		}
		key := m.Info.ProviderID + "/" + m.Info.ModelID
		at, seen := usage[key]
		if !seen {
			at = len(result.Usage)
			usage[key] = at
			result.Usage = append(result.Usage, platforms.HelperUsage{Provider: m.Info.ProviderID, Model: m.Info.ModelID})
		}
		total := &result.Usage[at]
		total.Cost += m.Info.Cost
		total.TokensInput += m.Info.Tokens.Input
		total.TokensOutput += m.Info.Tokens.Output
		total.TokensReasoning += m.Info.Tokens.Reasoning
		total.TokensCacheRead += m.Info.Tokens.Cache.Read
		total.TokensCacheWrite += m.Info.Tokens.Cache.Write
		var text strings.Builder
		for _, part := range m.Parts {
			switch part.Type {
			case "text":
				text.WriteString(part.Text)
			case "tool":
				toolUsed = true
			}
		}
		result.Text, failure = strings.TrimSpace(text.String()), nil
		if m.Info.Error != nil {
			message := m.Info.Error.Data.Message
			if message == "" {
				message = m.Info.Error.Name
			}
			failure = errors.New(message)
		}
	}
	switch {
	case toolUsed:
		failure = platforms.ErrHelperToolAccess
	case failure == nil && result.Text == "":
		failure = errors.New("the model returned no answer")
	}
	if failure != nil {
		result.Text = ""
	}
	return result, failure
}
