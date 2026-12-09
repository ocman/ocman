package antigravityhistory

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/db"
)

type transcriptStep struct {
	Index   *uint64   `json:"step_index"`
	Type    string    `json:"type"`
	Source  string    `json:"source"`
	Status  string    `json:"status"`
	At      time.Time `json:"created_at"`
	Model   string    `json:"model"`
	Content string    `json:"content"`
}

// maxRecord bounds one transcript line in memory.
const maxRecord = 8 << 20

func transcriptPath(id string) (string, error) {
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		return "", errors.New("unexpected native conversation ID")
	}
	return filepath.Join("brain", id, ".system_generated", "logs", "transcript.jsonl"), nil
}

func (i *Index) HistorySnapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	path, err := transcriptPath(id)
	if err != nil {
		return nil, indexError(err)
	}
	root, err := i.openRoot()
	if err != nil {
		return nil, indexError(err)
	}
	defer root.Close()
	file, before, err := openRegular(root, path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, indexError(err)
	}
	if file != nil {
		defer file.Close()
	}
	session, modified, err := i.readMetadata(ctx, root, id)
	if err != nil {
		return nil, err
	}
	// The text log is a projection, and a conversation may not have one yet.
	// Missing records must never authorize removal of previously imported rows.
	snapshot := &db.HistorySnapshot{Session: *session, Partial: true, ProjectDirectory: session.Directory, Version: historyVersion(modified, before)}
	if file != nil {
		err = readTranscript(ctx, file, snapshot)
	}
	after, statErr := fileFingerprint(root, path)
	if statErr != nil || before != after {
		return nil, db.ErrHistoryChanged
	}
	if err != nil {
		return nil, err
	}
	if snapshot.Session.TimeCreated == 0 {
		snapshot.Session.TimeCreated = fallbackCreated(session)
	}
	return snapshot, nil
}

// Ingestion stores the snapshot's creation time as-is, so a conversation
// without timestamped transcript steps must not report zero. The summary has
// no creation time; its earliest known activity bounds it from above.
func fallbackCreated(session *db.Session) int64 {
	if session.LastUserPromptAt != 0 && (session.TimeUpdated == 0 || session.LastUserPromptAt < session.TimeUpdated) {
		return session.LastUserPromptAt
	}
	return session.TimeUpdated
}

func readTranscript(ctx context.Context, file *os.File, snapshot *db.HistorySnapshot) error {
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), maxRecord)
	seen := make(map[uint64]bool)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		step, err := parseStep(scanner.Bytes())
		if err != nil {
			return err
		}
		if seen[*step.Index] {
			return indexError(errors.New("duplicate native transcript step"))
		}
		seen[*step.Index] = true
		if err := appendStep(snapshot, step); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return indexError(err)
	}
	return nil
}

func appendStep(out *db.HistorySnapshot, step transcriptStep) error {
	if step.At.IsZero() {
		return nil
	}
	created := step.At.UnixMilli()
	if out.Session.TimeCreated == 0 || created < out.Session.TimeCreated {
		out.Session.TimeCreated = created
	}
	message, part, err := stepMessage(out.Session.ID, step)
	if err != nil || message == nil {
		return err
	}
	out.Messages = append(out.Messages, *message)
	out.Parts = append(out.Parts, *part)
	return nil
}

// stepMessage projects one transcript step, returning nil for steps that are
// not user or assistant text.
func stepMessage(sessionID string, step transcriptStep) (*db.Message, *db.Part, error) {
	if step.At.IsZero() {
		return nil, nil, nil
	}
	created := step.At.UnixMilli()
	data := db.MessageData{Time: &db.TimeInfo{Created: created}}
	text := step.Content
	switch {
	case step.Type == "USER_INPUT" && step.Source == "USER_EXPLICIT":
		data.Role = "user"
		if body, ok := strings.CutPrefix(text, "<USER_REQUEST>\n"); ok {
			end := strings.LastIndex(body, "\n</USER_REQUEST>")
			if end < 0 {
				return nil, nil, indexError(errors.New("unclosed native user request"))
			}
			text = body[:end]
		}
	case step.Type == "PLANNER_RESPONSE" && step.Source == "MODEL":
		data.Role, data.ModelID = "assistant", step.Model
		if step.Status == "DONE" {
			data.Time.Completed = created
			data.Finish = "stop"
		}
	default:
		return nil, nil, nil
	}
	if text == "" {
		return nil, nil, nil
	}
	id := fmt.Sprintf("%s:step:%d", sessionID, *step.Index)
	message, err := json.Marshal(data)
	if err != nil {
		return nil, nil, err
	}
	part, err := json.Marshal(map[string]string{"type": "text", "text": text})
	if err != nil {
		return nil, nil, err
	}
	return &db.Message{ID: id, SessionID: sessionID, TimeCreated: created, Data: message},
		&db.Part{ID: id + ":text", MessageID: id, SessionID: sessionID, TimeCreated: created, Data: part}, nil
}

func parseStep(line []byte) (transcriptStep, error) {
	var step transcriptStep
	if err := json.Unmarshal(line, &step); err != nil || step.Index == nil {
		return step, indexError(errors.New("invalid native transcript record"))
	}
	return step, nil
}
