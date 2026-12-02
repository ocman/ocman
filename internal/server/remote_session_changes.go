package server

import (
	"context"
	"encoding/json"

	"github.com/ocman/ocman/internal/platforms"
)

// StreamRemoteSessionChanges exposes invalidations and idle edges, never conversation data or
// another owner's events. The broadcast hub coalesces slow consumers without
// blocking persistence callers, including the PR workflow mutex.
func (s *Server) StreamRemoteSessionChanges(ctx context.Context, send func(string, string, bool) error) error {
	sub, unsub := s.broadcastHub.subscribe()
	defer unsub()
	if err := send("", "", false); err != nil {
		return err
	}
	forward := func(ev broadcastEvent) error {
		idle := ev.event == "ocman.session.idle"
		if ev.event != "ocman.session.changed" && !idle {
			return nil
		}
		var change struct {
			Platform  string `json:"platform"`
			SessionID string `json:"sessionID"`
		}
		if json.Unmarshal(ev.data, &change) != nil || change.Platform == "" || change.SessionID == "" {
			return nil
		}
		if owner, _ := platforms.SplitPlatformID(change.Platform); owner != "" {
			return nil
		}
		return send(change.Platform, change.SessionID, idle)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev := <-sub.ch:
			if err := forward(ev); err != nil {
				return err
			}
		case <-sub.wake:
			for _, ev := range sub.takeBatch() {
				if err := forward(ev); err != nil {
					return err
				}
			}
		}
	}
}
