package server

import (
	"context"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// completionMaxAge bounds how long a change that no listed field shows can go
// unnoticed. It is below the snapshot backstop, so a backstop always reads again.
const completionMaxAge = time.Minute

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

type completionRead struct {
	life platforms.SessionLifecycle
	at   time.Time
}

// completionCache keeps settled lifecycle reads between push snapshots, which
// run up to once a second and would otherwise probe every unread session each
// time. The delivery check never uses it, so a turn that resumed behind an
// unchanged row is still caught before an alert is sent.
type completionCache struct {
	mu    sync.Mutex
	reads map[completionVersion]completionRead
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
	kept := make(map[completionVersion]completionRead, len(c.reads))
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
	read, ok := c.reads[version]
	c.mu.Unlock()
	if ok && time.Since(read.at) < completionMaxAge {
		return &read.life, nil
	}
	life, err := reader.SessionLifecycle(ctx, version.executionID)
	// Only a finished answer is settled: a running turn, or one without an
	// answer yet, can change before its row does.
	if err != nil || !pushableCompletion(life) {
		return life, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reads == nil {
		c.reads = map[completionVersion]completionRead{}
	}
	c.reads[version] = completionRead{life: *life, at: time.Now()}
	return life, nil
}

// pushableCompletion rejects a stale row whose turn resumed or has no answer.
func pushableCompletion(life *platforms.SessionLifecycle) bool {
	return life != nil && life.LatestMessageRole == "assistant" && life.LatestMessageID != "" &&
		(life.Status == db.StatusWaiting || life.Status == db.StatusError || life.Status == db.StatusDone)
}
