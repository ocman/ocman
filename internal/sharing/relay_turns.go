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

// shareTurn is one completed turn: the messages from its prompt through its
// final reply, and the cursor to record once it is published.
type shareTurn struct {
	Messages []db.Message
	Parts    []db.Part
	Cursor   string
	CursorAt int64
}

// shareBacklog is every completed turn after a link's cursor, in order.
type shareBacklog struct {
	Session *db.Session
	Turns   []shareTurn
}

// after drops the turns up to and including cursor, so one backlog read from
// refreshed history serves every batch that drains it. ok is false when the
// cursor is not one of the backlog's turns.
func (b shareBacklog) after(cursor string) (shareBacklog, bool) {
	for i, turn := range b.Turns {
		if turn.Cursor == cursor {
			b.Turns = b.Turns[i+1:]
			return b, true
		}
	}
	return b, false
}

// batch combines the first n turns into one upsert chunk.
func (b shareBacklog) batch(n int) (relayChunk, string, int64) {
	chunk := relayChunk{Session: b.Session, Messages: []db.Message{}, Parts: []db.Part{}, ReadOnly: true}
	for _, turn := range b.Turns[:n] {
		chunk.Messages = append(chunk.Messages, turn.Messages...)
		chunk.Parts = append(chunk.Parts, turn.Parts...)
	}
	last := b.Turns[n-1]
	return chunk, last.Cursor, last.CursorAt
}

// shareTurnsAfter selects the completed turns after the link's cursor. An
// idle event is a wakeup, not the identity of the turn to publish: the
// transcript can already hold several completed turns and part of an
// unfinished one. Never advance past a nonterminal tail.
func shareTurnsAfter(detail *platforms.SessionDetail, link state.ShareLink) shareBacklog {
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
	backlog := shareBacklog{Session: detail.Session}
	turnOf := map[string]int{}
	start := 0
	for i, msg := range messages {
		var data shareMessageData
		if json.Unmarshal(msg.Data, &data) == nil && data.Role == "user" && !data.Synthetic {
			start = i
		}
		if !completedShareReply(msg) {
			continue
		}
		for _, selected := range messages[start : i+1] {
			turnOf[selected.ID] = len(backlog.Turns)
		}
		backlog.Turns = append(backlog.Turns, shareTurn{Messages: messages[start : i+1], Parts: []db.Part{}, Cursor: msg.ID, CursorAt: msg.TimeCreated})
		start = i + 1
	}
	for _, part := range detail.Parts {
		if n, ok := turnOf[part.MessageID]; ok {
			backlog.Turns[n].Parts = append(backlog.Turns[n].Parts, part)
		}
	}
	for i := range backlog.Turns {
		backlog.Turns[i].Parts = truncateShareParts(backlog.Turns[i].Parts, sharePartTextLimit)
	}
	return backlog
}
