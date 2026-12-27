package server

import (
	"context"
	"encoding/json"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionupdates"
	"github.com/ocman/ocman/internal/state"
)

func (s *Server) sessionUpdatesModule() *sessionupdates.Module {
	return s.sessionUpdatesV.get(func() *sessionupdates.Module {
		return sessionupdates.New(sessionupdates.Deps{
			Read: func(ctx context.Context, key sessionupdates.Key) (*db.Session, error) {
				adapter, ok := s.registry.Get(platforms.ID(key.Platform))
				if !ok {
					return nil, platforms.ErrNotFound
				}
				reader, ok := adapter.(platforms.SidebarSessionReader)
				if !ok {
					return nil, platforms.ErrUnsupported
				}
				row, err := reader.SidebarSession(ctx, key.SessionID)
				if err != nil || row == nil {
					return nil, err
				}
				rows := []db.Session{*row}
				// The single-row read names the native platform. PR watches and creator
				// provenance are keyed by the connection and public conversation ID.
				rows[0].Platform = key.Platform
				conversation, switched, err := s.committedConversationKey(ctx, rows[0].ID)
				if err != nil {
					return nil, err
				}
				var conversations map[string]state.Key
				if switched {
					conversations = map[string]state.Key{rows[0].ID: conversation}
				}
				if err := s.overlayPRWatchTasks(ctx, rows, conversations); err != nil {
					return nil, err
				}
				if err := s.applyConversationRowFlags(ctx, &rows[0], conversations); err != nil {
					return nil, err
				}
				// Creators belong to the original connection, not the active execution's.
				rawID, rawPlatform := rows[0].ID, rows[0].Platform
				if a, err := s.handoffModule().ActiveCommitted(ctx, rawID); err != nil {
					return nil, err
				} else if a.Root != "" {
					rows[0].ID = a.Root
					if orig, err := s.handoffModule().OriginalCommitted(ctx, a.Root); err != nil {
						return nil, err
					} else if orig != "" {
						rows[0].Platform = orig
					}
				}
				if err := s.enrichSidebarCreators(ctx, rows); err != nil {
					return nil, err
				}
				rows[0].ID, rows[0].Platform = rawID, rawPlatform
				if err := s.handoffModule().ProjectLineageCommitted(ctx, &rows[0]); err != nil {
					return nil, err
				}
				return &rows[0], nil
			},
			Publish: func(update sessionupdates.Update) {
				payload := map[string]any{"platform": update.Platform, "sessionID": update.SessionID, "revision": update.Revision}
				if update.Row != nil && update.Row.ID == update.SessionID && update.Row.Platform == update.Platform {
					payload["session"], payload["patch"] = update.Row, update.Row
				}
				data, _ := json.Marshal(payload)
				s.broadcastGlobalEvent("ocman.session.changed", data)
			},
		})
	})
}

func (s *Server) enqueueSidebarChange(platform, id string) bool {
	if s.broadcastHub == nil || !s.broadcastHub.hasSubscribers() {
		return false
	}
	if s.registry == nil {
		return false
	}
	var resolved bool
	platform, resolved = s.publicSessionPlatform(platform, id)
	if !resolved {
		return false
	}
	adapter, ok := s.registry.Get(platforms.ID(platform))
	if !ok {
		return false
	}
	if _, ok := adapter.(platforms.SidebarSessionReader); !ok {
		return false
	}
	return s.sessionUpdatesModule().Submit(sessionupdates.Key{Platform: platform, SessionID: id}, s.sessionRevision.Add(1))
}

func (h *broadcastHub) hasSubscribers() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs) > 0
}

// Assign ordering before slow snapshot reads, not when they finally publish.
// Partial events share this sequence so a delayed row cannot rewind live status.
func (s *Server) versionSessionEvent(event string, data []byte) []byte {
	if event != "ocman.session.changed" {
		return data
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return data
	}
	var platform, id string
	_ = json.Unmarshal(fields["platform"], &platform)
	_ = json.Unmarshal(fields["sessionID"], &id)
	if platform == "" || id == "" {
		return data
	}
	if _, ok := fields["revision"]; !ok {
		fields["revision"], _ = json.Marshal(s.sessionRevision.Add(1))
		data, _ = json.Marshal(fields)
	}
	return data
}

func (s *Server) broadcastSidebarChanged(platform, id string) {
	s.sessionSnapshots.invalidateSoon()
	if !s.enqueueSidebarChange(platform, id) {
		s.broadcastSessionPatch(platform, id, nil)
	}
}
