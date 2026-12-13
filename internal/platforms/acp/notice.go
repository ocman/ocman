package acpexec

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/ocman/ocman/internal/providerprotocol"
)

type NoticeNotification struct {
	SessionID string `json:"sessionId"`
	Update    struct {
		Kind        string `json:"sessionUpdate"`
		Severity    string `json:"severity"`
		Title       string `json:"title"`
		Description string `json:"description"`
	} `json:"update"`
}

func (w *wire) handleNotice(raw json.RawMessage) bool {
	if !bytes.Contains(raw, []byte("notice")) {
		return false
	}
	var n NoticeNotification
	if json.Unmarshal(raw, &n) != nil || n.Update.Kind != "notice" {
		return false
	}
	if handler := w.callbacks.handlers.Notice; handler != nil && n.SessionID != "" && strings.TrimSpace(n.Update.Title) != "" && len(n.Update.Title) <= 1024 && len(n.Update.Description) <= 8192 {
		handler(n)
	}
	return true
}

// PublishNotice is best effort. A notice can never fail a session operation.
func PublishNotice(n NoticeNotification, publish func(providerprotocol.Event, func()) error) {
	props, _ := json.Marshal(providerprotocol.SessionNotice{SessionID: n.SessionID, Severity: n.Update.Severity, Title: n.Update.Title, Description: n.Update.Description})
	if err := publish(providerprotocol.Event{Type: providerprotocol.EventSessionNotice, Properties: props}, nil); err != nil {
		slog.Warn("Publishing ACP session notice", "native_session_id", n.SessionID, "error", err)
	}
}
