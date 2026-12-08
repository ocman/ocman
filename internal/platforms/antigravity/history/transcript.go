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
	session, modified, err := readMetadata(ctx, root, id)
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
	return snapshot, nil
}

func readTranscript(ctx context.Context, file *os.File, snapshot *db.HistorySnapshot) error {
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 8<<20)
	seen := make(map[uint64]bool)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var step transcriptStep
		if err := json.Unmarshal(scanner.Bytes(), &step); err != nil || step.Index == nil {
			return indexError(errors.New("invalid native transcript record"))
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
	data := db.MessageData{Time: &db.TimeInfo{Created: created}}
	text := step.Content
	switch {
	case step.Type == "USER_INPUT" && step.Source == "USER_EXPLICIT":
		data.Role = "user"
		if body, ok := strings.CutPrefix(text, "<USER_REQUEST>\n"); ok {
			end := strings.LastIndex(body, "\n</USER_REQUEST>")
			if end < 0 {
				return indexError(errors.New("unclosed native user request"))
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
		return nil
	}
	if text == "" {
		return nil
	}
	id := fmt.Sprintf("%s:step:%d", out.Session.ID, *step.Index)
	message, err := json.Marshal(data)
	if err != nil {
		return err
	}
	part, err := json.Marshal(map[string]string{"type": "text", "text": text})
	if err != nil {
		return err
	}
	out.Messages = append(out.Messages, db.Message{ID: id, SessionID: out.Session.ID, TimeCreated: created, Data: message})
	out.Parts = append(out.Parts, db.Part{ID: id + ":text", MessageID: id, SessionID: out.Session.ID, TimeCreated: created, Data: part})
	return nil
}
