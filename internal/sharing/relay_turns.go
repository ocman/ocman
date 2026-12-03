package sharing

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

type shareMessageData struct {
	db.MessageData
	Summary   bool `json:"summary"`
	Synthetic bool `json:"synthetic"`
}

func completedShareReply(data shareMessageData) bool {
	if data.Role != "assistant" || data.Summary {
		return false
	}
	messageError := string(data.Error)
	if messageError == "null" {
		messageError = ""
	}
	return db.InferStoredSessionStatus(data.Role, data.Finish, messageError) != db.StatusBusy
}

// An idle event is a wakeup, not the identity of the turn to publish. The
// owner's fresh transcript can already contain another completed turn and
// part of an unfinished one. Never advance past a nonterminal tail.
func remoteShareTurns(detail *platforms.SessionDetail, link state.ShareLink) (relayChunk, string, error) {
	messages := detail.Messages
	baseline := link.RelayTurnCursor
	if baseline == "" && link.RelayTurnCutoff != 0 {
		if detail.SharingBaseline == nil {
			return relayChunk{}, "", fmt.Errorf("remote sharing checkpoint unavailable; update the session owner")
		}
		baseline = *detail.SharingBaseline
	}
	if baseline != "" {
		i := slices.IndexFunc(messages, func(msg db.Message) bool { return msg.ID == baseline })
		if i == -1 {
			return relayChunk{}, "", fmt.Errorf("published turn cursor absent from retained history")
		}
		messages = messages[i+1:]
	}
	var selected []db.Message
	var cursor string
	start := 0
	for i, msg := range messages {
		var data shareMessageData
		if json.Unmarshal(msg.Data, &data) != nil {
			continue
		}
		if data.Role == "user" && !data.Synthetic {
			start = i
		}
		if !completedShareReply(data) {
			continue
		}
		selected = append(selected, messages[start:i+1]...)
		cursor, start = msg.ID, i+1
	}
	if cursor == "" {
		return relayChunk{}, "", nil
	}
	ids := make(map[string]bool, len(selected))
	for _, msg := range selected {
		ids[msg.ID] = true
	}
	parts := make([]db.Part, 0)
	for _, part := range detail.Parts {
		if ids[part.MessageID] {
			parts = append(parts, part)
		}
	}
	return relayChunk{Session: detail.Session, Messages: selected, Parts: truncateShareParts(parts, sharePartTextLimit), ReadOnly: true}, cursor, nil
}
