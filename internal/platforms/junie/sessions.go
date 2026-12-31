package junie

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	"github.com/shirou/gopsutil/v4/process"
)

var (
	errOpenElsewhere = errors.New("the session is open in another Junie process")
	errNotFound      = errors.New("the session no longer exists in Junie")
)

func openElsewhere(err error) bool { return errors.Is(err, errOpenElsewhere) }
func notFound(err error) bool      { return errors.Is(err, errNotFound) }

// checkExists looks for the directory of a session, because Junie answers a
// load of an unknown ID by creating an empty session.
func checkExists(root, id string) error {
	if !acpbackend.ValidID(id) {
		return errNotFound
	}
	_, err := os.Stat(filepath.Join(root, "sessions", id))
	if errors.Is(err, os.ErrNotExist) {
		return errNotFound
	}
	return err
}

// checkOpen also refuses a session that another live Junie has open. Junie
// itself does not: both would write to it, and neither sees the other's turns.
func checkOpen(root, id string) error {
	if err := checkExists(root, id); err != nil {
		return err
	}
	// Junie writes a file per open session and removes it on close. The format
	// is undocumented, so anything unexpected counts as not open.
	entries, _ := os.ReadDir(filepath.Join(root, "processes"))
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.Contains(entry.Name(), id) && holds(filepath.Join(root, "processes", entry.Name()), id) {
			return errOpenElsewhere
		}
	}
	return nil
}

// startSlack allows for the precision of a process's start time.
const startSlack = 2 * time.Second

// holds reports whether the entry at path names a live process with id open. An
// entry outlives a killed process, whose ID another program can then get.
func holds(path, id string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var entry struct {
		PID       int32  `json:"pid"`
		SessionID string `json:"sessionId"`
		StartedAt int64  `json:"startedAt"` // when the session was opened, in Unix milliseconds
	}
	if json.NewDecoder(io.LimitReader(f, 64<<10)).Decode(&entry) != nil || entry.SessionID != id || entry.PID <= 0 {
		return false
	}
	if alive, err := process.PidExists(entry.PID); err != nil || !alive {
		return false
	}
	p, err := process.NewProcess(entry.PID)
	if err != nil {
		return false
	}
	started, err := p.CreateTime()
	return err != nil || entry.StartedAt <= 0 || started <= entry.StartedAt+startSlack.Milliseconds()
}

// origin reads the local time in the ID of a prompt, "prompt-261231-123524-x564"
// or "msg-261231-…". Junie reports no other times.
func origin(p acp.SessionNotification) (string, int64) {
	u := p.Update.UserMessageChunk
	if u == nil || u.MessageId == nil {
		return "", 0
	}
	fields := strings.Split(string(*u.MessageId), "-")
	if len(fields) < 3 || fields[0] != "prompt" && fields[0] != "msg" {
		return "", 0
	}
	at, err := time.ParseInLocation("060102-150405", fields[1]+"-"+fields[2], time.Local)
	if err != nil {
		return "", 0
	}
	return "", at.UnixMilli()
}

// historyEnd recognizes the first update after the replayed messages. Junie then
// sends its current state, such as the error of a turn that failed.
func historyEnd(p acp.SessionNotification) bool { return p.Update.AvailableCommandsUpdate != nil }
