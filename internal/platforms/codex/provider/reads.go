package codexprovider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

func (b *backend) serveRead(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	path, q := r.URL.Path, r.URL.Query()
	var v any
	var err error
	switch {
	case path == "/catalog":
		v = &platforms.DirectoryCatalog{Commands: b.acp.directoryCommands(q.Get("directory"))}
	case path == "/account":
		v, err = b.acp.account(ctx)
	case path == "/sessions" && q.Get("live") != "":
		v = b.statuses()
	case path == "/sessions" && q.Get("runtime") != "":
		v = b.runtime(q.Get("directory"))
	case path == "/permissions" || path == "/questions":
		v = b.pendingPrompts(q.Get("sessionID"), path == "/questions")
	case strings.HasPrefix(path, "/sessions/") && strings.HasSuffix(path, "/lifecycle"):
		v, err = b.lifecycle(ctx, strings.TrimSuffix(strings.TrimPrefix(path, "/sessions/"), "/lifecycle"))
	default:
		providersupervisor.WriteJSON(w, http.StatusNotImplemented, providerprotocol.Error{Code: "unsupported", Message: "unsupported operation"})
		return
	}
	reply(w, v, err)
}

// statuses lists the sessions whose status this supervisor settled.
func (b *backend) statuses() []db.Session {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []db.Session{}
	for id, s := range b.sessions {
		if s.status != "" {
			out = append(out, db.Session{ID: id, Status: s.status})
		}
	}
	return out
}

// runtime lists the sessions this supervisor drove or created.
func (b *backend) runtime(dir string) []db.Session {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []db.Session{}
	for id, s := range b.sessions {
		if s.dir != "" && (dir == "" || dir == s.dir) {
			row := s.metadata
			row.ID, row.Platform, row.Title, row.Directory = id, PlatformID, s.title, s.dir
			row.Status, row.LiveConnection = b.statusLocked(id, ""), true
			out = append(out, row)
		}
	}
	return out
}

// statusLocked is the session's settled status: this supervisor's own when
// it drove a turn, else the stored inference settled as unobserved.
func (b *backend) statusLocked(id string, inferred db.SessionStatus) db.SessionStatus {
	if s := b.sessions[id]; s != nil {
		if s.running {
			return db.StatusBusy
		}
		if s.status != "" {
			return s.status
		}
	}
	if inferred == "" {
		inferred = db.StatusDone
	}
	return db.SettleSessionStatus(db.TurnUnobserved, false, inferred)
}

// history reads a thread's stored conversation without token usage. A thread this supervisor
// created that has no stored history yet reads as empty.
func (b *backend) history(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	c, _, err := b.conn(ctx)
	if err != nil {
		return nil, err
	}
	snap, err := (&HistoryReader{Client: c}).NativeSnapshot(ctx, id)
	if errors.Is(err, platforms.ErrNotFound) {
		b.mu.Lock()
		var dir, title string
		if s := b.sessions[id]; s != nil {
			dir, title = s.dir, s.title
		}
		b.mu.Unlock()
		if dir != "" {
			return &db.HistorySnapshot{Session: db.Session{ID: id, Platform: PlatformID, Title: title, Directory: dir},
				InferredStatus: db.StatusDone, Messages: []db.Message{}, Parts: []db.Part{}}, nil
		}
	}
	return snap, err
}

// lifecycleAttempts bounds how often a settled thread is read again when its
// history moved: a turn's last writes can land just after it settles.
const lifecycleAttempts = 3

// lifecycle answers a running turn from the live view. Its history is written
// continuously, so reading all of it is slow and usually fails as changed.
func (b *backend) lifecycle(ctx context.Context, id string) (*platforms.SessionLifecycle, error) {
	for attempt := 1; ; attempt++ {
		if out := b.runningLifecycle(id); out != nil {
			return out, nil
		}
		snap, err := b.history(ctx, id)
		if err == nil {
			out := StoredLifecycle(snap)
			b.mu.Lock()
			out.Status = b.statusLocked(id, snap.InferredStatus)
			b.mu.Unlock()
			return out, nil
		}
		if !errors.Is(err, db.ErrHistoryChanged) || attempt == lifecycleAttempts {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt) * 100 * time.Millisecond):
		}
	}
}

// runningLifecycle is nil unless this supervisor is driving a turn. The latest
// message is the turn's own, or empty until its first one is published.
func (b *backend) runningLifecycle(id string) *platforms.SessionLifecycle {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.sessions[id]
	if s == nil || !s.running {
		return nil
	}
	out := &platforms.SessionLifecycle{Status: db.StatusBusy}
	for _, entry := range slices.Backward(s.view) {
		if !strings.HasPrefix(entry.key, "m:") {
			continue
		}
		var props struct {
			Info struct {
				ID   string `json:"id"`
				Role string `json:"role"`
				Time struct {
					Created int64 `json:"created"`
				} `json:"time"`
			} `json:"info"`
		}
		if json.Unmarshal(entry.event.Properties, &props) == nil {
			out.LatestMessageID, out.LatestMessageCreated, out.LatestMessageRole = props.Info.ID, props.Info.Time.Created, props.Info.Role
		}
		break
	}
	return out
}
