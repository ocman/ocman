package codexprovider

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/db"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
)

const (
	// completeInventoryInterval bounds how long a change that does not move a
	// thread's update time stays unnoticed: a rename or deletion by another Codex
	// process. App-server notifications cannot replace it, because a server only
	// reports what it did itself.
	completeInventoryInterval = 10 * time.Minute
	// recentPage is the first page of a recent listing. An idle poll reads one
	// active and one archived page of this size.
	recentPage = 25
	// recentSlack covers the one-second resolution of update times and the delay
	// between a write and the time recorded for it.
	recentSlack = 2 * time.Second
)

// inventoryCache is the last complete inventory, updated by recent listings and
// snapshots. entries keeps the newest change first.
type inventoryCache struct {
	mu         sync.Mutex
	entries    []db.HistoryEntry
	index      map[string]int // position of each ID in entries
	listedAt   time.Time      // start of the last successful listing
	completeAt time.Time      // start of the last complete listing; zero before the first
}

// noteRead records the version of a snapshot. Otherwise a thread whose update
// time did not move, such as a renamed one, would differ from its stored
// version on every poll until the next complete listing.
func (c *inventoryCache) noteRead(id, version string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i, ok := c.index[id]; ok {
		c.entries[i].Version = version
	}
}

// set requires c.mu and takes ownership of entries.
func (c *inventoryCache) set(entries []db.HistoryEntry) {
	c.entries, c.index = entries, make(map[string]int, len(entries))
	for i, e := range entries {
		c.index[e.ID] = i
	}
}

func (c *inventoryCache) read() (versions map[string]string, listedAt, completeAt time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	versions = make(map[string]string, len(c.entries))
	for _, e := range c.entries {
		versions[e.ID] = e.Version
	}
	return versions, c.listedAt, c.completeAt
}

// merge puts changed entries first, keeps every other one and returns a copy.
func (c *inventoryCache) merge(changed []db.HistoryEntry, started time.Time) []db.HistoryEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(changed) > 0 {
		c.set(mergeEntries(changed, c.entries))
	}
	c.listedAt = started
	return slices.Clone(c.entries)
}

func (c *inventoryCache) replace(entries []db.HistoryEntry, started time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.set(slices.Clone(entries))
	c.listedAt, c.completeAt = started, started
}

// mergeEntries returns first followed by the entries only second has. Each ID
// appears once: a thread archived while paging can be found in both lists.
func mergeEntries(first, second []db.HistoryEntry) []db.HistoryEntry {
	out := make([]db.HistoryEntry, 0, len(first)+len(second))
	seen := make(map[string]bool, len(first)+len(second))
	for _, entries := range [][]db.HistoryEntry{first, second} {
		for _, e := range entries {
			if !seen[e.ID] {
				seen[e.ID] = true
				out = append(out, e)
			}
		}
	}
	return out
}

func inventoryParams(archived bool) codexappserver.ThreadListParams {
	return codexappserver.ThreadListParams{SourceKinds: codexappserver.AllSourceKinds, Archived: &archived,
		SortKey: "updated_at", SortDirection: "desc"}
}

// Inventory lists every stored thread, archived ones and subagent threads
// included. A failed listing is an error, never an empty inventory.
func (h *HistoryReader) Inventory(ctx context.Context) ([]db.HistoryEntry, error) {
	started := time.Now()
	out, err := h.listThreads(ctx)
	if err != nil {
		return nil, err
	}
	// A thread updated or unarchived while paging moves to a page already read.
	// One this reader listed before is absent only when a second listing agrees.
	known, _, _ := h.inventory.read()
	for _, e := range out {
		delete(known, e.ID)
	}
	if len(known) > 0 {
		again, err := h.listThreads(ctx)
		if err != nil {
			return nil, err
		}
		out = mergeEntries(again, out)
	}
	h.inventory.replace(out, started)
	return out, nil
}

func (h *HistoryReader) listThreads(ctx context.Context) ([]db.HistoryEntry, error) {
	var out []db.HistoryEntry
	seen := map[string]bool{}
	for _, archived := range []bool{false, true} {
		threads, err := h.Client.ListThreads(ctx, inventoryParams(archived))
		if err != nil {
			return nil, fmt.Errorf("listing codex threads: %w", err)
		}
		for i := range threads {
			if t := &threads[i]; !t.Ephemeral && !seen[t.ID] {
				seen[t.ID] = true
				out = append(out, db.HistoryEntry{ID: t.ID, Version: threadVersion(t)})
			}
		}
	}
	return out, nil
}

// RecentInventory reads only the most recently updated threads and merges them
// into the last complete inventory, or takes a complete one when it is due. It
// implements platforms.HistoryRecentReader: a deleted thread stays listed until
// the next complete inventory.
func (h *HistoryReader) RecentInventory(ctx context.Context) (entries []db.HistoryEntry, complete bool, err error) {
	known, listedAt, completeAt := h.inventory.read()
	started := time.Now()
	if completeAt.IsZero() || started.Sub(completeAt) >= completeInventoryInterval {
		entries, err = h.Inventory(ctx)
		return entries, err == nil, err
	}
	var changed []db.HistoryEntry
	for _, archived := range []bool{false, true} {
		found, err := h.recentThreads(ctx, archived, known, listedAt.Add(-recentSlack).Unix())
		if err != nil {
			return nil, false, err
		}
		changed = append(changed, found...)
	}
	// Nothing is recorded before both lists are read, so a failure between pages
	// cannot hide the changes on the pages that were not reached.
	return h.inventory.merge(changed, started), false, nil
}

// recentThreads pages from the newest thread until a page holds only known
// versions and reaches back before since. Without the second condition a change
// sorted behind known threads with the same timestamp would be missed.
func (h *HistoryReader) recentThreads(ctx context.Context, archived bool, known map[string]string, since int64) ([]db.HistoryEntry, error) {
	params := inventoryParams(archived)
	params.Limit = recentPage
	var changed []db.HistoryEntry
	cursors := map[string]bool{}
	for {
		threads, next, err := h.Client.ListThreadsPage(ctx, params)
		if err != nil {
			return nil, fmt.Errorf("listing recent codex threads: %w", err)
		}
		settled := len(threads) > 0 && threads[len(threads)-1].UpdatedAt < since
		for i := range threads {
			t := &threads[i]
			if t.Ephemeral {
				continue
			}
			if version := threadVersion(t); known[t.ID] != version {
				known[t.ID] = version
				changed = append(changed, db.HistoryEntry{ID: t.ID, Version: version})
				settled = false
			}
		}
		if settled || next == "" {
			return changed, nil
		}
		if cursors[next] {
			return nil, fmt.Errorf("listing recent codex threads: repeated cursor %q", next)
		}
		cursors[next] = true
		params.Cursor, params.Limit = next, 0
	}
}
