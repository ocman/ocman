package prworkflow

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/forge/forgehttp"
	log "github.com/sirupsen/logrus"
)

// refreshSaved is one run of the pr-status worker.
func (m *Module) refreshSaved(ctx context.Context) {
	m.refreshStatuses(ctx)
	m.backfillStats(ctx)
}

func missingStats(pr forge.PR) bool {
	return pr.CreatedAt.IsZero() || pr.Additions == nil || pr.Deletions == nil
}

// backfillStats reads the creation date and changed lines of PRs linked before
// these were saved. Merged and closed PRs are never reread otherwise.
func (m *Module) backfillStats(ctx context.Context) {
	if m.d.ResolveForge == nil {
		return
	}
	links, err := m.readLinks(ctx, "")
	if err != nil {
		if ctx.Err() == nil {
			log.WithError(err).Warn("read linked PRs for stats backfill")
		}
		return
	}
	groups := map[string][]Link{}
	var keys []string // in stored order
	for _, l := range links {
		if !missingStats(l.PR) || l.Number <= 0 || !forge.ValidRepo(l.Remote.Repo) {
			continue
		}
		// Prefixed, because a status read keeps its own retry for the same PR.
		key := "stats:" + prStatusURL(l)
		if m.statusRetry[key].at.After(m.now()) {
			continue
		}
		if groups[key] == nil {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], l)
	}
	hosts := map[string]forge.Forge{} // nil: skip the host for this run
	lookups := 0
	for _, key := range keys {
		if ctx.Err() != nil || lookups >= statusRefreshBatch {
			return
		}
		owned := m.ownedHere(ctx, groups[key])
		if len(owned) == 0 {
			continue
		}
		l := owned[0]
		host := watchHost(l)
		f, seen := hosts[host]
		if !seen {
			f = m.statusForge(ctx, l)
			hosts[host] = f
		}
		if f == nil || m.hostPaused(l) {
			continue
		}
		lookups++
		checked := m.observationTime()
		pr, err := lookupStats(ctx, f, l)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if m.statusFailed(key, host, err) {
				hosts[host] = nil
			}
			continue
		}
		if missingStats(pr) {
			// This forge does not report them; ask again only now and then.
			retry := m.statusRetry[key]
			retry.at = m.now().Add(statusRetryMax)
			m.statusRetry[key] = retry
		} else {
			delete(m.statusRetry, key)
		}
		for _, l := range owned {
			if err := m.saveStats(ctx, l, pr); err != nil {
				logStatusSave(ctx, l, err)
			}
		}
		if pr.Status == "merged" {
			// Final, and a closed PR is not polled again. Watches save their own.
			m.saveStatus(ctx, owned, pr, checked)
		}
	}
}

func lookupStats(ctx context.Context, f forge.Forge, l Link) (forge.PR, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return f.LookupPR(forgehttp.WithFreshReads(ctx), l.Remote.Repo, l.Number)
}

// saveStats changes only the backfilled fields, so it cannot undo a status or
// watch saved during the lookup. Fields the forge left out are kept.
func (m *Module) saveStats(ctx context.Context, l Link, pr forge.PR) error {
	// Only values the forge reported: a null in a merge patch deletes the key.
	patch, err := json.Marshal(map[string]any{"pr": struct {
		CreatedAt time.Time `json:"createdAt,omitzero"`
		Additions *int      `json:"additions,omitempty"`
		Deletions *int      `json:"deletions,omitempty"`
	}{pr.CreatedAt, pr.Additions, pr.Deletions}})
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, err = m.d.DB.SQL().ExecContext(ctx, `UPDATE session_pull_request SET payload=json_patch(payload, ?5)
		WHERE session_id=?1 AND host=?2 AND repo=?3 AND number=?4`,
		l.SessionID, l.Remote.Host, l.Remote.Repo, l.Number, string(patch))
	return err
}
