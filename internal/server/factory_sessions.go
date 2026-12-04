package server

import (
	"context"

	"github.com/ocman/ocman/internal/state"
)

// factoryAttemptID tags one session detail the way applySessionState tags the
// list. Lookup failures must not be mistaken for an untagged session. The
// probe set is the detail's own and parent identities under both the route
// platform and its folded state platform, so tag values match the full-map
// read while the query stays constant-size.
func (s *Server) factoryAttemptID(ctx context.Context, platform, sessionID, parentID string) (string, error) {
	if s.stateDB == nil {
		return "", nil
	}
	statePlatform := s.sessionStatePlatform(platform)
	keys := []state.Key{{Platform: platform, SessionID: sessionID}, {Platform: statePlatform, SessionID: sessionID}}
	if parentID != "" && parentID != sessionID {
		keys = append(keys, state.Key{Platform: platform, SessionID: parentID}, state.Key{Platform: statePlatform, SessionID: parentID})
	}
	tags, err := s.stateDB.FactorySessionsFor(ctx, keys)
	if err != nil {
		return "", err
	}
	if attemptID := s.sessionAssociationID(tags, platform, sessionID); attemptID != "" {
		return attemptID, nil
	}
	return s.sessionAssociationID(tags, platform, parentID), nil
}
