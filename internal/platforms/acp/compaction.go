package acpexec

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/sessioncompaction"
)

func (w *wire) handleCompaction(ctx context.Context, raw json.RawMessage) (bool, error) {
	if w.callbacks.handlers.Compaction == nil || !bytes.Contains(raw, []byte(`"compaction_`)) {
		return false, nil
	}
	var p struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			Kind    string          `json:"sessionUpdate"`
			ID      string          `json:"compactionId"`
			Status  string          `json:"status"`
			Summary json.RawMessage `json:"summary"`
			Error   json.RawMessage `json:"error"`
			Meta    json.RawMessage `json:"_meta"`
			Content json.RawMessage `json:"content"`
		} `json:"update"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return false, nil
	}
	u := p.Update
	c := sessioncompaction.Patch{ID: u.ID, ObservedAt: time.Now().UnixNano()}
	switch u.Kind {
	case "compaction_update":
		if u.Status == "" {
			return true, nil
		}
		c.Status, c.Summary, c.Error, c.Meta = u.Status, u.Summary, u.Error, u.Meta
	case "compaction_summary_chunk":
		if len(u.Content) == 0 || u.Content[0] != '{' {
			return true, nil
		}
		c.Chunk = u.Content
	default:
		return false, nil
	}
	if p.SessionID == "" || c.ID == "" || len(c.ID) > 1024 || len(raw) > 512<<10 {
		return true, nil
	}
	var summary []json.RawMessage
	var message *string
	if (len(c.Summary) > 0 && json.Unmarshal(c.Summary, &summary) != nil) || (len(c.Error) > 0 && json.Unmarshal(c.Error, &message) != nil) {
		return true, nil
	}
	err := w.callbacks.handlers.Compaction(ctx, providerprotocol.SessionCompactionEvent{SessionID: p.SessionID, Patch: c})
	if err != nil && w.callbacks.sessionFailed != nil {
		w.callbacks.sessionFailed(acp.SessionId(p.SessionID), err)
	}
	return true, err
}

func PublishCompaction(p providerprotocol.SessionCompactionEvent, publish func(providerprotocol.Event, func()) error) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return publish(providerprotocol.Event{Type: providerprotocol.EventSessionCompaction, Properties: data}, nil)
}
