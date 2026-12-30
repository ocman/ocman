package claudecode

import (
	"context"
	"errors"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/claude/provider"
	"github.com/ocman/ocman/internal/platforms/provider"
)

// Only the owning supervisor's runtime inventory can prove a pre-transcript
// child's identity. Status-only observations and shared history cannot.
func (c *claudeProjects) runtimeSession(ctx context.Context, id string) (*db.Session, error) {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	type result struct {
		adapter *provider.Adapter
		rows    []db.Session
		err     error
	}
	adapters := c.adapters()
	results := make(chan result, len(adapters))
	for _, a := range adapters {
		go func() {
			rows, err := a.RuntimeSessions(probe)
			results <- result{a, rows, err}
		}()
	}
	claims := map[*provider.Adapter]*db.Session{}
	var failures error
	for range adapters {
		r := <-results
		failures = errors.Join(failures, r.err)
		for _, row := range r.rows {
			if row.ID == id {
				claims[r.adapter] = &row
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var session *db.Session
	var owner *provider.Adapter
	if len(claims) > 1 {
		// Supervisors share the ownership file, so all of them list a session
		// that has not started yet. Only its recorded owner settles that.
		if _, owned := claudeprovider.OwnedProjectRoot(c.statePath, id); owned {
			owner = c.owner(id)
		}
		if session = claims[owner]; session == nil {
			return nil, platforms.ErrBusy
		}
	}
	for a, row := range claims {
		if owner == nil {
			owner, session = a, row
		}
	}
	if failures != nil {
		return nil, errors.Join(platforms.ErrPlatformUnreachable, failures)
	}
	if session == nil {
		return nil, platforms.ErrNotFound
	}
	c.bindSession(id, owner)
	return session, nil
}
