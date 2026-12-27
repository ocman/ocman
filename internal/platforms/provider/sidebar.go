package provider

import (
	"maps"
	"time"

	"github.com/ocman/ocman/internal/platforms"
)

func (a *Adapter) CachedSessionAvailable() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return !a.draining && (a.ctx == nil || a.ctx.Err() == nil)
}

// liveStateLostLocked reports whether the headless stream has been down too
// long for cached status and prompts to describe the supervisor: it may have
// died mid-turn, and then never reports the turn's end. LiveStatus still returns
// that state, because cleanup and ownership checks must assume work goes on.
func (a *Adapter) liveStateLostLocked() bool {
	return !a.headlessConnected && !a.headlessLost.IsZero() && time.Since(a.headlessLost) > liveStateGrace
}

func (a *Adapter) CachedSessionObservations() map[string]platforms.LiveState {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := map[string]platforms.LiveState{}
	neverConnected := !a.headlessConnected && a.headlessLost.IsZero()
	if neverConnected || a.liveStateLostLocked() || a.draining || (a.ctx != nil && a.ctx.Err() != nil) {
		return out
	}
	maps.Copy(out, a.live)
	for _, p := range a.permissions {
		if id, ok := p["sessionID"].(string); ok {
			v := out[id]
			v.PendingPermission = true
			out[id] = v
		}
	}
	for _, p := range a.questions {
		if id, ok := p["sessionID"].(string); ok {
			v := out[id]
			v.PendingQuestion = true
			out[id] = v
		}
	}
	return out
}
