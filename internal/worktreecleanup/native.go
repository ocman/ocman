package worktreecleanup

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

const (
	// nativeRefresh is how old the platforms' own session lists may be when a
	// removal starts. Admission accepts twice that, so a sweep that just checked
	// never lists them again while session work is paused.
	nativeRefresh = 10 * time.Minute
	// nativeTimeout bounds the whole read. It stays well under the minute a hub
	// allows for a removal, which includes this read on the owner.
	nativeTimeout = 20 * time.Second
	// nativeRetry divides the accepted age while a platform's answer is missing,
	// so its veto returns within a minute or two. Admission still accepts twice
	// what a removal does, so the retry also happens before the lease.
	nativeRetry = 10
)

type nativeSession struct {
	key       state.Key // routing key and session ID
	directory string
}

// NativeSessions remembers what connected platforms list themselves. Listing
// takes seconds on a large history, so all removals of a sweep share one read,
// made before the maintenance lease is taken. Share one value per server.
type NativeSessions struct {
	mu         sync.Mutex
	at         time.Time
	rows       []nativeSession
	incomplete bool // a platform did not answer
}

// read lists the sessions again when the last list is older than maxAge, or
// sooner when that list is incomplete. A platform that cannot answer in time is
// left out: the database decides, not the platform.
func (n *NativeSessions) read(ctx context.Context, entries []platforms.RegistryEntry, now time.Time, maxAge time.Duration) ([]nativeSession, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.incomplete {
		maxAge /= nativeRetry
	}
	if !n.at.IsZero() && now.Sub(n.at) < maxAge {
		return n.rows, nil
	}
	readCtx, cancel := context.WithTimeout(ctx, nativeTimeout)
	defer cancel()
	// Side by side, so a platform that hangs cannot use up another's time.
	lists := make([][]nativeSession, len(entries))
	var failed atomic.Bool
	var wg sync.WaitGroup
	for i, entry := range entries {
		reader, ok := entry.Platform.(platforms.RuntimeSessionReader)
		if remote, _ := platforms.SplitPlatformID(string(entry.Key)); remote != "" || !ok {
			continue
		}
		wg.Go(func() {
			rows, err := reader.GetSessionIdentities(readCtx)
			if err != nil {
				failed.Store(true)
				log.WithError(err).WithFields(log.Fields{"component": "worktreecleanup", "platform": string(entry.Key)}).Debug("worktree cleanup: platform cannot list its own sessions")
				return
			}
			for _, row := range rows {
				lists[i] = append(lists[i], nativeSession{key: state.Key{Platform: string(entry.Key), SessionID: row.ID}, directory: row.Directory})
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	n.at, n.rows, n.incomplete = now, slices.Concat(lists...), failed.Load()
	return n.rows, nil
}
