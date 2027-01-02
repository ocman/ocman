package server

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

// publicSessionPlatform resolves only persisted provenance. Native kind and
// canonical ID remain the keys used by lifecycle callbacks and internal state.
func (s *Server) publicSessionPlatform(platform, id string) (string, bool) {
	if s == nil || s.registry == nil || id == "" {
		return platform, true
	}
	if s.stateDB != nil || s.canonicalRow != nil {
		row, err := s.canonicalSessionRow(s.lifetime(), id)
		if err == nil {
			_, key, ok := s.registry.PlatformForCanonicalSource(s.lifetime(), row.OwnerID, row.Platform, row.SourceKey)
			if !ok {
				return s.legacySessionPlatform(platform, row)
			}
			// An already public key must agree with the persisted source too.
			owner, kind := platforms.SplitPlatformID(platform)
			if platform != "" && platform != string(key) && (kind != row.Platform || owner != "" && owner != row.OwnerID) {
				return "", false
			}
			return string(key), true
		}
		if !errors.Is(err, sessioncatalog.ErrNotFound) {
			return "", false
		}
	}
	// Legacy native IDs need no catalogue. Do not use a same-kind connection
	// as a substitute when canonical provenance is missing.
	if s.hasNamedSessionPlatform(platform) {
		return "", false
	}
	return platform, true
}

// canonicalSessionRow reads persisted provenance for one session ID. The
// canonicalRow seam lets tests count identity reads; production always
// runs the catalogue on top of state.db.
func (s *Server) canonicalSessionRow(ctx context.Context, id string) (sessioncatalog.Session, error) {
	if s.canonicalRow != nil {
		return s.canonicalRow(ctx, id)
	}
	catalogue, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		return sessioncatalog.Session{}, err
	}
	return catalogue.GetCanonical(ctx, id)
}

// canonicalSessionRows is canonicalSessionRow for many IDs. Sessions without
// provenance, including all of them when there is no catalogue, are left out.
func (s *Server) canonicalSessionRows(ctx context.Context, ids []string) (map[string]sessioncatalog.Session, error) {
	if s.canonicalRow == nil && s.stateDB != nil {
		catalogue, err := sessioncatalog.New(s.stateDB)
		if err != nil {
			return nil, err
		}
		return catalogue.GetCanonicalMany(ctx, ids)
	}
	rows := make(map[string]sessioncatalog.Session, len(ids))
	for _, id := range ids {
		row, err := s.canonicalSessionRow(ctx, id)
		if errors.Is(err, sessioncatalog.ErrNotFound) || errors.Is(err, sessioncatalog.ErrInvalid) {
			continue
		}
		if err != nil {
			return nil, err
		}
		rows[id] = row
	}
	return rows, nil
}

func eventNativeKind(adapter platforms.Platform) string {
	if native, ok := adapter.(interface{ NativeKind() platforms.ID }); ok {
		return string(native.NativeKind())
	}
	_, kind := platforms.SplitPlatformID(string(adapter.ID()))
	return kind
}

func (s *Server) hasNamedSessionPlatform(platform string) bool {
	owner, kind := platforms.SplitPlatformID(platform)
	for _, entry := range s.registry.Entries() {
		entryOwner, entryKind := platforms.SplitPlatformID(string(entry.Key))
		nativeKind := eventNativeKind(entry.Platform)
		if entryKind != nativeKind && (platform == "" || platform == string(entry.Key) || owner == entryOwner && kind == nativeKind) {
			return true
		}
	}
	return false
}

// An unnamed registration has no durable connection source resolver.
// Only its original native registration may retain the old wire identity.
func (s *Server) legacySessionPlatform(platform string, row sessioncatalog.Session) (string, bool) {
	owner, _ := platforms.SplitPlatformID(platform)
	if s.hasNamedSessionPlatform(platforms.CompoundPlatformID(row.OwnerID, row.Platform)) || owner == "" && s.hasNamedSessionPlatform(row.Platform) {
		return "", false
	}
	key := platform
	if key == "" {
		key = row.Platform
	}
	adapter, ok := s.registry.Get(platforms.ID(key))
	keyOwner, keyKind := platforms.SplitPlatformID(key)
	if !ok || keyKind != row.Platform || eventNativeKind(adapter) != row.Platform || keyOwner != "" && keyOwner != row.OwnerID {
		return "", false
	}
	if source, ok := adapter.(interface{ ReadSourceKeys() []string }); ok && !slices.Contains(source.ReadSourceKeys(), row.SourceKey) {
		return "", false
	}
	return key, true
}

// publicSessionEvent normalizes a copy of the wire payload, never callback state.
// The caller must keep the original data for history ingestion and other hooks.
func (s *Server) publicSessionEvent(event string, data []byte) ([]byte, bool) {
	switch event {
	case "ocman.queue.updated", "ocman.session.changed", "ocman.session.status", "ocman.session.activity", "ocman.session.idle", "ocman.session.seen", "ocman.permission.resolved", "ocman.question.resolved", sessionModelsEvent:
	default:
		return data, true
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return data, true
	}
	var platform, id string
	_ = json.Unmarshal(fields["platform"], &platform)
	_ = json.Unmarshal(fields["sessionID"], &id)
	if id == "" {
		return data, true
	}
	if event == "ocman.session.seen" || event == "ocman.session.changed" && fields["session"] == nil && fields["patch"] == nil {
		if a, err := s.handoffModule().Active(s.lifetime(), id); err == nil && a.Root == id {
			fields["platform"], _ = json.Marshal(a.Platform)
			data, _ = json.Marshal(fields)
			return data, true
		}
	}
	key, ok := s.publicSessionPlatform(platform, id)
	if !ok {
		return nil, false
	}
	public, ok := s.publicConversationID(id)
	if !ok {
		return nil, false
	}
	if key == "" && public == id {
		return data, true
	}
	if key != "" {
		fields["platform"], _ = json.Marshal(key)
	}
	publicID, _ := json.Marshal(public)
	if public != id {
		fields["sessionID"] = publicID
	}
	for _, field := range []string{"session", "patch"} {
		var row map[string]json.RawMessage
		if json.Unmarshal(fields[field], &row) != nil || row == nil {
			continue
		}
		if _, exists := row["platform"]; exists && key != "" {
			row["platform"] = fields["platform"]
		}
		var rowID string
		if public != id && json.Unmarshal(row["id"], &rowID) == nil && rowID == id {
			row["id"] = publicID
		}
		fields[field], _ = json.Marshal(row)
	}
	data, _ = json.Marshal(fields)
	return data, true
}

// publicConversationID names the conversation a platform session executes after
// a platform switch. Events from a replaced execution would overwrite the
// conversation's live state, so they are not published.
func (s *Server) publicConversationID(id string) (string, bool) {
	if s.stateDB == nil {
		return id, true
	}
	a, err := s.handoffModule().Active(s.lifetime(), id)
	if err != nil || a.Root == "" {
		return id, true
	}
	if a.Binding != id {
		return "", false
	}
	return a.Root, true
}
