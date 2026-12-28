package server

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/prworkflow"
)

const (
	// Recent turns are read again so a PR missed after a failure is still linked.
	prTranscriptMessages = 200
	prTranscriptChildren = 20
)

// prToolCaller names the session an MCP caller context asserts.
func (s *Server) prToolCaller(ctx context.Context, kind, native string) (prworkflow.Target, error) {
	if s.sessions == nil {
		return prworkflow.Target{}, platforms.ErrHistoryUnavailable
	}
	row, err := s.sessions.LookupLocalCaller(ctx, kind, native)
	if err != nil {
		return prworkflow.Target{}, err
	}
	return prworkflow.Target{Platform: row.Platform, SessionID: row.ID, Directory: row.Directory, RemoteID: "local"}, nil
}

// prOutput reads a local session's recent output with that of the native
// subagents active in the same period. A subagent can outlive its parent's
// turn, so its own output is read when it ends, for its root session.
func (s *Server) prOutput(ctx context.Context, platform, id string) (prworkflow.Output, error) {
	adapter, ok := s.registry.Get(platforms.ID(platform))
	if !ok {
		return prworkflow.Output{}, platforms.ErrPlatformUnreachable
	}
	detail, err := recentSession(ctx, adapter, id)
	if err != nil {
		return prworkflow.Output{}, err
	}
	root := rootSession(detail)
	out := prworkflow.Output{
		Target:      prworkflow.Target{Platform: platform, SessionID: root.ID, Directory: root.Directory, RemoteID: "local"},
		Transcripts: []prworkflow.Transcript{detail.Parts},
		CompletedAt: time.UnixMilli(detail.Session.LastTurnCompletedAt),
	}
	if root.ID != id {
		return out, nil
	}
	var since int64
	if len(detail.Messages) > 0 {
		since = detail.Messages[0].TimeCreated
	}
	for _, child := range recentSubagents(detail.SessionTree, id, since) {
		// One unreadable subagent must not hide what the session itself created.
		if d, err := recentSession(ctx, adapter, child); err == nil {
			out.Transcripts = append(out.Transcripts, d.Parts)
		}
	}
	return out, ctx.Err()
}

// rootSession is the session itself, or the root above a native subagent. A
// session tree holds only native relatives, so a session that an agent started
// as its own conversation has no parent there.
func rootSession(detail *platforms.SessionDetail) db.Session {
	root := *detail.Session
	for range detail.SessionTree { // bounds a cyclic tree
		i := slices.IndexFunc(detail.SessionTree, func(row db.Session) bool { return row.ID == root.ParentID })
		if root.ParentID == "" || i < 0 {
			break
		}
		root = detail.SessionTree[i]
	}
	return root
}

// recentSession reads id after its latest output is stored: a turn's end can be
// announced before that.
func recentSession(ctx context.Context, adapter platforms.Platform, id string) (*platforms.SessionDetail, error) {
	if history, ok := adapter.(platforms.SessionCacheMaintainer); ok {
		if err := history.RefreshSession(ctx, id); err != nil {
			return nil, fmt.Errorf("refreshing session history: %w", err)
		}
	}
	detail, err := adapter.Session(ctx, id, prTranscriptMessages, 0)
	if err == nil && (detail == nil || detail.Session == nil) {
		err = platforms.ErrNotFound
	}
	return detail, err
}

// recentSubagents returns the other sessions of root's tree that were active
// since then, newest first. A session tree holds only native relatives.
func recentSubagents(tree []db.Session, root string, since int64) []string {
	rows := make([]db.Session, 0, len(tree))
	for _, row := range tree {
		if row.ID != root && row.TimeUpdated >= since {
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, func(a, b db.Session) int { return cmp.Compare(b.TimeUpdated, a.TimeUpdated) })
	ids := make([]string, 0, prTranscriptChildren)
	for _, row := range rows[:min(len(rows), prTranscriptChildren)] {
		ids = append(ids, row.ID)
	}
	return ids
}
