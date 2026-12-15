package owned

import (
	"context"
	"encoding/json"
	"slices"
	"sync"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"golang.org/x/sync/semaphore"
)

// Only joined headless consumers update this cache. Browser replay must never
// restore an old task after its completion has already been observed.
type backgroundState struct {
	updates  platforms.ObservationMutex
	mu       sync.RWMutex
	sessions map[string]platforms.BackgroundSnapshot
	ready    bool
	version  uint64

	// The derived cache belongs to this adapter's immutable owner and physical
	// source. Serialize misses, but never block raw event ingestion on SQL.
	refresh *semaphore.Weighted
	derived *derivedBackground
}

type derivedBackground struct {
	version, overrideRevision uint64
	overrides                 map[string]map[string]string
	sessions                  map[string]platforms.BackgroundSnapshot
	counts                    map[string][2]int // total, services
}

func (a *Adapter) observeBackground(raw []byte, kind string) {
	var event struct {
		Type       string          `json:"type"`
		Properties json.RawMessage `json:"properties"`
		Payload    json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(raw, &event) != nil {
		return
	}
	if len(event.Payload) > 0 {
		a.observeBackground(event.Payload, "")
		return
	}
	if event.Type != "" {
		kind = event.Type
	}
	props := event.Properties
	if len(props) == 0 {
		props = raw
	}
	if kind != "server.connected" && kind != "ocman.session.background" {
		return
	}
	a.background.updates.Lock()
	defer a.background.updates.Unlock()
	a.background.mu.Lock()
	defer a.background.mu.Unlock()
	if a.background.sessions == nil {
		a.background.sessions = map[string]platforms.BackgroundSnapshot{}
	}
	switch kind {
	case "server.connected":
		var snapshot struct {
			Counts  map[string]int             `json:"backgroundTasks"`
			Details map[string]json.RawMessage `json:"backgroundTaskDetails"`
		}
		if json.Unmarshal(props, &snapshot) != nil || snapshot.Counts == nil {
			return
		}
		clear(a.background.sessions)
		a.background.ready = true
		a.background.version++ // authoritative reconnect snapshot, including omissions
		for id, count := range snapshot.Counts {
			if count >= 0 {
				a.background.sessions[id] = platforms.BackgroundSnapshot{Count: count, Tasks: decodeBackgroundTasks(snapshot.Details[id])}
			}
		}
	case "ocman.session.background":
		var update struct {
			SessionID string          `json:"sessionID"`
			Count     *int            `json:"count"`
			Tasks     json.RawMessage `json:"tasks"`
		}
		if json.Unmarshal(props, &update) == nil && update.SessionID != "" && update.Count != nil && *update.Count >= 0 {
			next := platforms.BackgroundSnapshot{Count: *update.Count, Tasks: decodeBackgroundTasks(update.Tasks)}
			previous, exists := a.background.sessions[update.SessionID]
			if !exists || previous.Count != next.Count || !slices.Equal(previous.Tasks, next.Tasks) {
				a.background.sessions[update.SessionID] = next
				a.background.version++
			}
		}
	}
}

// A malformed detail must not erase an otherwise valid absolute count. Work
// without usable details is still a finite task and continues to gate archives.
func decodeBackgroundTasks(raw json.RawMessage) []db.BackgroundTask {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	var tasks []db.BackgroundTask
	for _, item := range items {
		var task db.BackgroundTask
		if json.Unmarshal(item, &task) == nil && task.ID != "" {
			tasks = append(tasks, task)
		}
	}
	return tasks
}

// backgroundSnapshot is immutable after publication. Conversation reads and
// sidebar ticks share it, while native foreground state is sampled separately.
func (a *Adapter) backgroundSnapshot(ctx context.Context) (*derivedBackground, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b := &a.background
	if err := b.refresh.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer b.refresh.Release(1)
	revision := a.store.BackgroundLifecycleRevision()
	var overrides map[string]map[string]string
	if b.derived != nil && b.derived.overrideRevision == revision {
		overrides = b.derived.overrides
	} else {
		var err error
		overrides, err = a.store.BackgroundLifecycles(ctx, a.owner, a.source.Platform, a.source.SourceKey)
		if err != nil {
			return nil, err
		}
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b.derived != nil && b.derived.version == b.version && b.derived.overrideRevision == revision {
		return b.derived, nil
	}
	next := &derivedBackground{
		version: b.version, overrideRevision: revision, overrides: overrides,
		sessions: make(map[string]platforms.BackgroundSnapshot, len(b.sessions)),
		counts:   make(map[string][2]int, len(b.sessions)),
	}
	for id, snapshot := range b.sessions {
		seen := map[string]bool{}
		var tasks []db.BackgroundTask
		if snapshot.Tasks != nil {
			tasks = make([]db.BackgroundTask, 0, len(snapshot.Tasks))
		}
		for _, task := range snapshot.Tasks {
			if snapshot.Count == 0 || task.ID == "" || seen[task.ID] {
				continue
			}
			seen[task.ID] = true
			if lifecycle := overrides[id][task.ID]; lifecycle != "" {
				task.Lifecycle = lifecycle
			}
			if task.Lifecycle != "service" {
				task.Lifecycle = "task"
			}
			tasks = append(tasks, task)
		}
		snapshot.Tasks = tasks
		next.sessions[id] = snapshot
		next.counts[id] = [2]int{snapshot.Count, serviceCount(snapshot)}
	}
	b.derived = next
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return next, nil
}

func serviceCount(snapshot platforms.BackgroundSnapshot) int {
	n := 0
	for _, task := range snapshot.Tasks {
		if task.Lifecycle == "service" {
			n++
		}
	}
	return min(n, snapshot.Count)
}

func (a *Adapter) backgroundObservations(ctx context.Context, observations map[string]platforms.LiveState) error {
	snapshot, err := a.backgroundSnapshot(ctx)
	if err != nil {
		return err
	}
	for id, counts := range snapshot.counts {
		live := observations[id]
		live.BackgroundTaskCount, live.BackgroundServiceCount = counts[0], counts[1]
		observations[id] = live
	}
	return nil
}

func (a *Adapter) BackgroundTasks(ctx context.Context, id string) (*platforms.BackgroundSnapshot, error) {
	native, err := a.nativeID(ctx, id)
	if err != nil {
		return nil, err
	}
	snapshots, err := a.backgroundSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	snapshot := snapshots.sessions[native]
	snapshot.Tasks = slices.Clone(snapshot.Tasks)
	return &snapshot, nil
}

func (a *Adapter) SetBackgroundLifecycle(ctx context.Context, req platforms.SetBackgroundLifecycleRequest) error {
	if req.Lifecycle != "task" && req.Lifecycle != "service" {
		return sessioncatalog.ErrInvalid
	}
	snapshot, err := a.BackgroundTasks(ctx, req.SessionID)
	if err != nil {
		return err
	}
	for _, task := range snapshot.Tasks {
		if task.ID == req.TaskID {
			return a.store.SetBackgroundLifecycle(ctx, req.SessionID, req.TaskID, req.Lifecycle)
		}
	}
	return platforms.ErrNotFound
}
