package worktreecleanup

import (
	"context"
	"sync"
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
	nativeTimeout = 30 * time.Second
)

type nativeSession struct {
	key       state.Key // routing key and session ID
	directory string
}

// NativeSessions remembers what connected platforms list themselves. Listing
// takes seconds on a large history, so all removals of a sweep share one read,
// made before the maintenance lease is taken. Share one value per server.
type NativeSessions struct {
	mu   sync.Mutex
	at   time.Time
	rows []nativeSession
}

// read lists the sessions again when the last list is older than maxAge. A
// platform that cannot answer is left out: the database decides, not the platform.
func (n *NativeSessions) read(ctx context.Context, entries []platforms.RegistryEntry, now time.Time, maxAge time.Duration) ([]nativeSession, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.at.IsZero() && now.Sub(n.at) < maxAge {
		return n.rows, nil
	}
	var out []nativeSession
	for _, entry := range entries {
		reader, ok := entry.Platform.(platforms.RuntimeSessionReader)
		if remote, _ := platforms.SplitPlatformID(string(entry.Key)); remote != "" || !ok {
			continue
		}
		readCtx, cancel := context.WithTimeout(ctx, nativeTimeout)
		rows, err := reader.GetSessionIdentities(readCtx)
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			log.WithError(err).WithFields(log.Fields{"component": "worktreecleanup", "platform": string(entry.Key)}).Debug("worktree cleanup: platform cannot list its own sessions")
			continue
		}
		for _, row := range rows {
			out = append(out, nativeSession{key: state.Key{Platform: string(entry.Key), SessionID: row.ID}, directory: row.Directory})
		}
	}
	n.at, n.rows = now, out
	return out, nil
}
