package server

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// overlayPRWatchTasks adds owner-local work after platform observations. It must
// precede completion decisions without changing the agent's foreground status.
// Watches and archives of a switched conversation are stored under its public
// ID, which conversations resolves for a row that still names its execution.
func (s *Server) overlayPRWatchTasks(ctx context.Context, sessions []db.Session, conversations map[string]state.Key) error {
	if len(sessions) == 0 {
		return nil
	}
	counts, err := s.prWorkflowModule().BackgroundCounts(ctx)
	if err != nil {
		return err
	}
	// Read each owner's watch counts once, not once per session. Failure keeps
	// the last owner observation rather than silently clearing background work.
	type ownerResult struct{ counts map[string]int }
	remoteCounts := map[string]*ownerResult{}
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, row := range sessions {
		owner, _ := platforms.SplitPlatformID(row.Platform)
		if owner == "" {
			continue
		}
		if _, read := remoteCounts[row.Platform]; read {
			continue
		}
		result := &ownerResult{}
		remoteCounts[row.Platform] = result
		if p, ok := s.registry.Get(platforms.ID(row.Platform)); ok {
			if workflow, ok := p.(platforms.PullRequestWorkflow); ok {
				wg.Add(1)
				go func() {
					defer wg.Done()
					response, err := workflow.PullRequestOperation(readCtx, platforms.PullRequestRequest{Operation: "counts"})
					var counts map[string]int
					if err == nil && response.Status == 200 && json.Unmarshal(response.Body, &counts) == nil {
						result.counts = counts
					}
				}()
			}
		}
	}
	wg.Wait()
	stateKey := func(row *db.Session) state.Key {
		if key, ok := conversations[row.ID]; ok {
			return key
		}
		return state.Key{Platform: s.sessionStatePlatform(row.Platform), SessionID: row.ID}
	}
	var watched []int
	for i := range sessions {
		ids := [...]string{sessions[i].ID, sessions[i].ExecutionID, stateKey(&sessions[i]).SessionID}
		count := 0
		for _, platform := range []string{sessions[i].Platform, s.sessionStatePlatform(sessions[i].Platform)} {
			for _, id := range ids {
				count = max(count, counts[state.Key{Platform: platform, SessionID: id}])
			}
		}
		if owner, _ := platforms.SplitPlatformID(sessions[i].Platform); owner != "" {
			ownerCount := sessions[i].ApplicationBackgroundTaskCount
			if result := remoteCounts[sessions[i].Platform]; result != nil && result.counts != nil {
				ownerCount = max(result.counts[ids[0]], result.counts[ids[1]], result.counts[ids[2]])
			}
			// During the legacy transfer both databases can briefly contain the
			// same watch. Never double-count it.
			count = max(count, ownerCount)
		}
		sessions[i].BackgroundTaskCount -= sessions[i].ApplicationBackgroundTaskCount
		sessions[i].ApplicationBackgroundTaskCount = count
		if count := sessions[i].ApplicationBackgroundTaskCount; count > 0 {
			sessions[i].BackgroundTaskCount += count
			watched = append(watched, i)
		}
	}
	if len(watched) == 0 || s.stateDB == nil {
		return nil
	}
	keys := make([]state.Key, 0, len(watched))
	for _, i := range watched {
		keys = append(keys, stateKey(&sessions[i]))
	}
	archives, mode, err := s.stateDB.SidebarArchives(ctx, keys)
	if err != nil {
		return err
	}
	// Compact owner reads already settled archive visibility before the hub's
	// watches were added. Reapply only the completion hold, preserving other flags.
	for _, i := range watched {
		row := &sessions[i]
		if at, archived := archives[stateKey(row)]; archived && !s.shouldResurfaceSession(ctx, *row, at, mode) {
			row.Archived = true
		}
	}
	return nil
}
