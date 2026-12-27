package server

import (
	"context"
	"sync"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// completionVersion names one finished turn as its owner lists it. Any new
// activity changes it.
type completionVersion struct {
	platform, executionID                           string
	status                                          db.SessionStatus
	timeUpdated, lastMessageAt, lastTurnCompletedAt int64
}

func completionVersionOf(row *db.Session) completionVersion {
	return completionVersion{platform: row.Platform, executionID: executionID(row), status: row.Status,
		timeUpdated: row.TimeUpdated, lastMessageAt: row.LastMessageAt, lastTurnCompletedAt: row.LastTurnCompletedAt}
}

// completionCache keeps settled lifecycle reads between push snapshots, which
// run up to once a second and would otherwise probe every unread session each
// time. The delivery check never uses it, so a turn that resumed behind an
// unchanged row is still caught before an alert is sent. The notifications
// module calls forget where a change no row shows must be found.
type completionCache struct {
	mu    sync.Mutex
	reads map[completionVersion]platforms.SessionLifecycle
}

// forget makes the next snapshot read every lifecycle again.
func (c *completionCache) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads = nil
}

// retain drops every read that the current rows do not list.
func (c *completionCache) retain(rows []db.Session) {
	c.mu.Lock()
	defer c.mu.Unlock()
	kept := make(map[completionVersion]platforms.SessionLifecycle, len(c.reads))
	for i := range rows {
		version := completionVersionOf(&rows[i])
		if read, ok := c.reads[version]; ok {
			kept[version] = read
		}
	}
	c.reads = kept
}

func (c *completionCache) read(ctx context.Context, reader platforms.LifecycleReader, version completionVersion) (*platforms.SessionLifecycle, error) {
	c.mu.Lock()
	life, ok := c.reads[version]
	c.mu.Unlock()
	if ok {
		return &life, nil
	}
	fresh, err := reader.SessionLifecycle(ctx, version.executionID)
	// Only a finished answer is settled: a running turn, or one without an
	// answer yet, can change before its row does.
	if err != nil || !pushableCompletion(fresh) {
		return fresh, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reads == nil {
		c.reads = map[completionVersion]platforms.SessionLifecycle{}
	}
	c.reads[version] = *fresh
	return fresh, nil
}

// pushableCompletion rejects a stale row whose turn resumed or has no answer.
func pushableCompletion(life *platforms.SessionLifecycle) bool {
	return life != nil && life.LatestMessageRole == "assistant" && life.LatestMessageID != "" &&
		(life.Status == db.StatusWaiting || life.Status == db.StatusError || life.Status == db.StatusDone)
}
