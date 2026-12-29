package prworkflow

import (
	"context"
	"net/http"

	"github.com/ocman/ocman/internal/httpx"
)

// Resolve the public key without opening the session or taking the watch lock.
func (m *Module) localSnapshot(w http.ResponseWriter, r *http.Request) bool {
	q := r.URL.Query()
	platform, id := q.Get("platform"), r.PathValue("id")
	if q.Get("sidebar") != "1" || q.Get("snapshot") != "true" || platform == "" {
		return false
	}
	if m.d.Conversation != nil {
		var err error
		if platform, id, err = m.d.Conversation(r.Context(), platform, id); err != nil {
			httpx.Fail(w, "loading linked PRs", err, "Could not load linked PRs", http.StatusInternalServerError)
			return true
		}
	}
	m.writeSavedLinks(w, r, Target{Platform: platform, SessionID: id})
	return true
}

func targetOf(l Link) Target {
	return Target{Platform: l.Platform, SessionID: l.SessionID, Directory: l.Directory, RemoteID: l.RemoteID}
}

// ownerTarget adds the active execution a remote owner resolves for t.
func (m *Module) ownerTarget(ctx context.Context, t Target) (Target, error) {
	if m.d.Execution == nil {
		return t, nil
	}
	execution, err := m.d.Execution(ctx, t)
	t.Execution = execution
	return t, err
}
