package sharing

import (
	"encoding/json"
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

func completedShareReply(message db.Message) bool {
	var data shareMessageData
	if json.Unmarshal(message.Data, &data) != nil || data.Role != "assistant" || data.Summary {
		return false
	}
	messageError := string(data.Error)
	if messageError == "null" {
		messageError = ""
	}
	return db.InferStoredSessionStatus(data.Role, data.Finish, messageError) != db.StatusBusy
}

// lastCompletedReply is where a new share starts following turns: the
// snapshot already contains everything up to it.
func lastCompletedReply(messages []db.Message) (string, int64) {
	for i := len(messages) - 1; i >= 0; i-- {
		if completedShareReply(messages[i]) {
			return messages[i].ID, messages[i].TimeCreated
		}
	}
	return "", 0
}

// nextShareTurn selects the first completed turn after the link's cursor. An
// idle event is a wakeup, not the identity of the turn to publish: the
// transcript can already hold several completed turns and part of an
// unfinished one, so callers repeat until nothing is left. Never advance
// past a nonterminal tail.
func nextShareTurn(detail *platforms.SessionDetail, link state.ShareLink) (relayChunk, string, int64) {
	messages := detail.Messages
	if link.RelayTurnCursor != "" {
		if i := slices.IndexFunc(messages, func(msg db.Message) bool { return msg.ID == link.RelayTurnCursor }); i >= 0 {
			messages = messages[i+1:]
		} else {
			// The cursor reply was removed from retained history. Resume
			// after its timestamp, which came from the same transcript, so
			// already published turns are not repeated.
			i = slices.IndexFunc(messages, func(msg db.Message) bool { return msg.TimeCreated > link.RelayTurnCursorAt })
			if i < 0 {
				i = len(messages)
			}
			messages = messages[i:]
		}
	}
	var selected []db.Message
	var cursor string
	var cursorAt int64
	start := 0
	for i, msg := range messages {
		var data shareMessageData
		if json.Unmarshal(msg.Data, &data) == nil && data.Role == "user" && !data.Synthetic {
			start = i
		}
		if !completedShareReply(msg) {
			continue
		}
		selected = messages[start : i+1]
		cursor, cursorAt = msg.ID, msg.TimeCreated
		break
	}
	if cursor == "" {
		return relayChunk{}, "", 0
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
	return relayChunk{Session: detail.Session, Messages: selected, Parts: truncateShareParts(parts, sharePartTextLimit), ReadOnly: true}, cursor, cursorAt
}
