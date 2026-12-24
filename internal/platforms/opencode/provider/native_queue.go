package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"syscall"

	"github.com/ocman/ocman/internal/platforms"
)

var _ platforms.NativeQueue = (*Adapter)(nil)

// NativeQueued lists the prompts OpenCode v2 holds for the session's
// next idle boundary (inbox items with delivery "queue").
func (a *Adapter) NativeQueued(ctx context.Context, sessionID string) ([]platforms.NativeQueuedMessage, error) {
	port, _, err := a.resolvePortCtx(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	body, err := a.getJSON(ctx, port, "/api/session/"+url.PathEscape(sessionID)+"/inbox")
	if errors.Is(err, syscall.ECONNREFUSED) {
		return nil, fmt.Errorf("%w: %w", platforms.ErrPlatformUnreachable, err) // stopped, not just slow
	}
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []struct {
			ID       string `json:"id"`
			Type     string `json:"type"`
			Delivery string `json:"delivery"`
			Time     struct {
				Created int64 `json:"created"`
			} `json:"time"`
			Payload struct {
				Text  string            `json:"text"`
				Files []json.RawMessage `json:"files"`
			} `json:"payload"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("decoding OpenCode inbox: %w", err)
	}
	out := []platforms.NativeQueuedMessage{}
	for _, item := range resp.Data {
		if item.Type != "user" || item.Delivery != "queue" {
			continue
		}
		out = append(out, platforms.NativeQueuedMessage{
			ID: item.ID, Text: item.Payload.Text, HasImages: len(item.Payload.Files) > 0, CreatedAt: item.Time.Created,
		})
	}
	return out, nil
}

// CancelNativeQueued drops a held prompt from the session's inbox.
func (a *Adapter) CancelNativeQueued(ctx context.Context, req platforms.CancelNativeQueuedRequest) error {
	port, _, err := a.resolvePortCtx(ctx, req.SessionID)
	if err != nil {
		return err
	}
	err = a.sendJSON(ctx, http.MethodDelete, port,
		"/api/session/"+url.PathEscape(req.SessionID)+"/inbox/"+url.PathEscape(req.ID), nil)
	if isUpstreamNotFound(err) && !req.RequireReceipt {
		return nil // already delivered or cancelled
	}
	return err
}
