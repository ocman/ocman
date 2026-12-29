package backend

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
)

const (
	promptImagePending   = "pending"
	promptImageConfirmed = "confirmed"
	promptImageRejected  = "rejected"
)

// promptImageRecord persists the image attachments submitted with one managed
// Antigravity turn so history snapshots and reloads preserve them even though
// native transcript.jsonl records only text. Records are staged as pending
// before session/prompt and finalized with a small status entry afterward.
type promptImageRecord struct {
	ID       string                      `json:"id"`
	State    string                      `json:"state,omitempty"`
	NativeID string                      `json:"nativeId,omitempty"`
	After    string                      `json:"after,omitempty"`
	Skip     int                         `json:"skip,omitempty"`
	Text     string                      `json:"text,omitempty"`
	Created  int64                       `json:"created,omitempty"`
	Images   []platforms.ImageAttachment `json:"images,omitempty"`
}

const maxPromptImageLineBytes = httpx.MaxSendMessageBody + (1 << 20)

func promptImagesPath(bindingsDir, id string) (string, bool) {
	if bindingsDir == "" || !validID(id) {
		return "", false
	}
	return filepath.Join(bindingsDir, id+".images.jsonl"), true
}

func (b *backend) appendPromptImageRecord(s *session, rec promptImageRecord) error {
	path, ok := promptImagesPath(b.bindings, s.id)
	if !ok {
		return nil
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	var syncErr error
	if writeErr == nil {
		syncErr = f.Sync()
	}
	return errors.Join(writeErr, syncErr, f.Close())
}

// PromptImagesVersion returns a version suffix for any sidecar image records
// belonging to id in the managed store, or empty when none exist.
func PromptImagesVersion(stateDir, nativeRoot, id string) string {
	dir, err := bindingDirectory(stateDir, nativeRoot)
	if err != nil {
		return ""
	}
	return promptImagesVersionDir(dir, id)
}

func promptImagesVersionDir(bindingsDir, id string) string {
	path, ok := promptImagesPath(bindingsDir, id)
	if !ok {
		return ""
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return fmt.Sprintf(":img:%d:%d", info.Size(), info.ModTime().UnixNano())
}

func readPromptImagesDir(bindingsDir, id string) ([]promptImageRecord, string, error) {
	path, ok := promptImagesPath(bindingsDir, id)
	if !ok {
		return nil, "", nil
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if !info.Mode().IsRegular() {
		return nil, "", errors.New("invalid Antigravity prompt images file")
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", nil
		}
		return nil, "", err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64<<10), maxPromptImageLineBytes)
	var records []promptImageRecord
	byID := map[string]int{}
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec promptImageRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			return nil, "", err
		}
		if rec.ID != "" {
			if idx, ok := byID[rec.ID]; ok {
				if rec.State != "" {
					records[idx].State = rec.State
				}
				if rec.NativeID != "" {
					records[idx].NativeID = rec.NativeID
				}
				continue
			}
		}
		if len(rec.Images) != 0 {
			if rec.State == "" {
				rec.State = promptImageConfirmed
			}
			if rec.ID != "" {
				byID[rec.ID] = len(records)
			}
			records = append(records, rec)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, "", err
	}
	active := records[:0]
	for _, rec := range records {
		if rec.State != promptImageRejected {
			active = append(active, rec)
		}
	}
	return active, fmt.Sprintf(":img:%d:%d", info.Size(), info.ModTime().UnixNano()), nil
}

// MergePromptImages overlays persisted user image attachments onto a managed
// Antigravity history snapshot and updates its Version accordingly.
func MergePromptImages(stateDir, nativeRoot, id string, snapshot *db.HistorySnapshot) (*db.HistorySnapshot, error) {
	if snapshot == nil {
		return nil, nil
	}
	dir, err := bindingDirectory(stateDir, nativeRoot)
	if errors.Is(err, os.ErrNotExist) {
		return snapshot, nil
	}
	if err != nil {
		return nil, err
	}
	return mergePromptImagesDir(dir, id, snapshot)
}

func mergePromptImagesDir(bindingsDir, id string, snapshot *db.HistorySnapshot) (*db.HistorySnapshot, error) {
	if snapshot == nil {
		return nil, nil
	}
	records, version, err := readPromptImagesDir(bindingsDir, id)
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return snapshot, nil
	}
	out := *snapshot
	out.Messages = slices.Clone(snapshot.Messages)
	out.Parts = slices.Clone(snapshot.Parts)
	if version != "" {
		out.Version += version
	}
	applyPromptImages(&out, records)
	return &out, nil
}

func applyPromptImages(snapshot *db.HistorySnapshot, records []promptImageRecord) {
	texts := map[string]string{}
	roles := map[string]string{}
	for _, p := range snapshot.Parts {
		var d struct{ Type, Text string }
		if json.Unmarshal(p.Data, &d) == nil && d.Type == "text" && p.ID == p.MessageID+":text" {
			texts[p.MessageID] = d.Text
		}
	}
	for _, m := range snapshot.Messages {
		var d db.MessageData
		if json.Unmarshal(m.Data, &d) == nil {
			roles[m.ID] = d.Role
		}
	}
	cursor := 0
	for _, rec := range records {
		if rec.NativeID != "" {
			if idx := slices.IndexFunc(snapshot.Messages, func(m db.Message) bool { return m.ID == rec.NativeID }); idx >= 0 {
				msg := snapshot.Messages[idx]
				appendImageParts(snapshot, msg.ID, msg.TimeCreated, rec.Images)
				if idx+1 > cursor {
					cursor = idx + 1
				}
				continue
			}
		}
		start := cursor
		if rec.After != "" {
			idx := slices.IndexFunc(snapshot.Messages, func(m db.Message) bool { return m.ID == rec.After })
			if idx < 0 {
				continue
			}
			if idx+1 > start {
				start = idx + 1
			}
		}
		if rec.Text != "" {
			matched := -1
			remaining := rec.Skip
			for i := start; i < len(snapshot.Messages); i++ {
				m := snapshot.Messages[i]
				if roles[m.ID] == "user" && texts[m.ID] == rec.Text {
					if remaining > 0 {
						remaining--
						continue
					}
					matched = i
					break
				}
			}
			if matched < 0 {
				continue
			}
			msg := snapshot.Messages[matched]
			appendImageParts(snapshot, msg.ID, msg.TimeCreated, rec.Images)
			cursor = matched + 1
			continue
		}
		// Image-only prompt: native transcript.jsonl omits textless user steps,
		// so insert the synthetic user message right where the turn begins.
		if rec.ID == "" {
			continue
		}
		if rec.Skip > 0 {
			remaining := rec.Skip
			for start < len(snapshot.Messages) && remaining > 0 {
				if roles[snapshot.Messages[start].ID] == "user" && texts[snapshot.Messages[start].ID] != "" {
					remaining--
					start++
					for start < len(snapshot.Messages) && roles[snapshot.Messages[start].ID] != "user" {
						start++
					}
					continue
				}
				start++
			}
		}
		// A pending image-only record (in-flight or interrupted by shutdown) is
		// promoted only when an assistant reply appears immediately at start,
		// never across an intervening user turn.
		if rec.State == promptImagePending {
			if start >= len(snapshot.Messages) || roles[snapshot.Messages[start].ID] != "assistant" {
				continue
			}
		}
		if start > len(snapshot.Messages) {
			start = len(snapshot.Messages)
		}
		created := rec.Created
		if created <= 0 {
			created = snapshot.Session.TimeCreated
		}
		msgData, err := json.Marshal(db.MessageData{Role: "user", Time: &db.TimeInfo{Created: created}})
		if err != nil {
			continue
		}
		msg := db.Message{ID: rec.ID, SessionID: snapshot.Session.ID, TimeCreated: created, Data: msgData}
		snapshot.Messages = slices.Insert(snapshot.Messages, start, msg)
		roles[msg.ID] = "user"
		appendImageParts(snapshot, msg.ID, created, rec.Images)
		if snapshot.Session.TimeCreated == 0 || (created > 0 && created < snapshot.Session.TimeCreated) {
			snapshot.Session.TimeCreated = created
		}
		cursor = start + 1
	}
}

func appendImageParts(snapshot *db.HistorySnapshot, msgID string, created int64, images []platforms.ImageAttachment) {
	for i, img := range images {
		data, err := json.Marshal(map[string]string{
			"type": "file",
			"mime": img.Mime,
			"url":  img.URL,
		})
		if err != nil {
			continue
		}
		snapshot.Parts = append(snapshot.Parts, db.Part{
			ID:          fmt.Sprintf("%s:image:%d", msgID, i),
			MessageID:   msgID,
			SessionID:   snapshot.Session.ID,
			TimeCreated: created,
			Data:        data,
		})
	}
}

// reconcilePendingImages resolves any stale pending records left by an earlier
// crashed or stopped turn before a new turn is admitted on the same session:
// records already matched in baseSnap are confirmed; unmatched ones are rejected
// so an unsent prompt cannot attach to a later turn.
func (b *backend) reconcilePendingImages(s *session, baseSnap *db.HistorySnapshot) {
	records, _, err := readPromptImagesDir(b.bindings, s.id)
	if err != nil || len(records) == 0 {
		return
	}
	hasPending := false
	for _, rec := range records {
		if rec.State == promptImagePending {
			hasPending = true
			break
		}
	}
	if !hasPending {
		return
	}
	merged := &db.HistorySnapshot{}
	if baseSnap != nil {
		*merged = *baseSnap
		merged.Messages = slices.Clone(baseSnap.Messages)
		merged.Parts = slices.Clone(baseSnap.Parts)
	}
	applyPromptImages(merged, records)
	presentParts := map[string]string{}
	for _, p := range merged.Parts {
		if strings.HasSuffix(p.ID, ":image:0") {
			presentParts[p.MessageID] = p.ID
		}
	}
	for _, rec := range records {
		if rec.State != promptImagePending {
			continue
		}
		state := promptImageRejected
		if rec.Text == "" {
			if _, ok := presentParts[rec.ID]; ok {
				state = promptImageConfirmed
			}
		} else if len(presentParts) != 0 {
			for _, p := range merged.Parts {
				if p.ID == p.MessageID+":text" && strings.Contains(string(p.Data), rec.Text) {
					if _, ok := presentParts[p.MessageID]; ok {
						state = promptImageConfirmed
						break
					}
				}
			}
		}
		_ = b.appendPromptImageRecord(s, promptImageRecord{ID: rec.ID, State: state})
	}
}
