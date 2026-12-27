package server

import (
	"context"
	"maps"
	"sync"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// completionVersion names one finished turn as its owner lists it. Any new
// activity changes it, but a row can lag behind its agent.
type completionVersion struct {
	platform, sessionID, executionID                string
	status                                          db.SessionStatus
	timeUpdated, lastMessageAt, lastTurnCompletedAt int64
}

func completionVersionOf(row *db.Session) completionVersion {
	return completionVersion{platform: row.Platform, sessionID: row.ID, executionID: executionID(row), status: row.Status,
		timeUpdated: row.TimeUpdated, lastMessageAt: row.LastMessageAt, lastTurnCompletedAt: row.LastTurnCompletedAt}
}

// completionCache keeps settled lifecycle reads between push snapshots, which
// run up to once a second and would otherwise probe every unread session each
// time. The delivery check never uses it, so a turn that resumed behind an
// unchanged row is still caught before an alert is sent. A reported change
// drops its session's reads, and the notifications module calls forget where a
// change nothing reported must be found.
type completionCache struct {
	mu    sync.Mutex
	reads map[completionVersion]platforms.SessionLifecycle
	// reading lists the reads in progress. Forgetting one keeps its answer,
	// which may predate the change, out of the cache.
	reading map[completionVersion]bool
}

// forget makes the next snapshot read every lifecycle again.
func (c *completionCache) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads, c.reading = nil, nil
}

// forgetSession makes the next snapshot read one session again. Events name a
// session by its public or execution ID, and its platform by kind or by route,
// so only the ID is compared: a clash costs one extra read.
func (c *completionCache) forgetSession(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	named := func(version completionVersion) bool { return version.sessionID == id || version.executionID == id }
	maps.DeleteFunc(c.reads, func(version completionVersion, _ platforms.SessionLifecycle) bool { return named(version) })
	maps.DeleteFunc(c.reading, func(version completionVersion, _ bool) bool { return named(version) })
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
	if ok {
		c.mu.Unlock()
		return &life, nil
	}
	if c.reading == nil {
		c.reading = map[completionVersion]bool{}
	}
	c.reading[version] = true
	c.mu.Unlock()
	fresh, err := reader.SessionLifecycle(ctx, version.executionID)
	c.mu.Lock()
	defer c.mu.Unlock()
	current := c.reading[version]
	delete(c.reading, version)
	// Only a finished answer is settled: a running turn, or one without an
	// answer yet, can change before its row does.
	if err != nil || !current || !pushableCompletion(fresh) {
		return fresh, err
	}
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
