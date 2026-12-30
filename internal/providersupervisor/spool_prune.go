package providersupervisor

import (
	"time"

	log "github.com/sirupsen/logrus"
)

// prune truncates every session's acknowledged turns. Called with s.mu held.
func (s *Supervisor) prune() {
	for id, p := range s.sessions {
		s.pruneSession(id, p)
	}
}

// floor is the lowest sequence a consumer of session id may still need:
// leases scoped to another session do not hold it back.
func (s *Supervisor) floor(id string) uint64 {
	minimum := s.seq
	for lid, lease := range s.leases {
		if !lease.expires.IsZero() && time.Now().After(lease.expires) {
			delete(s.leases, lid)
			continue
		}
		if cur := lease.effectiveCursor(); (lease.session == "" || lease.session == id) && cur < minimum {
			minimum = cur
		}
	}
	return minimum
}

// retainLimit caps the records a session keeps for lagging leases. Past it,
// leases behind the session's acknowledged turns are invalidated instead.
var retainLimit = 2048

// evictProgressTestHook runs between evictBehind's two reads of a lease's
// delivery progress, so tests can complete a flush in that window.
var evictProgressTestHook = func() {}

// evictBehind invalidates the leases that hold session id below cursor: an
// unclaimed snapshot lease then fails with 409, and an attached stream ends,
// so either consumer takes a new snapshot.
func (s *Supervisor) evictBehind(id string, cursor uint64) {
	for lid, lease := range s.leases {
		if lease.session != "" && lease.session != id {
			continue
		}
		// Read inFlight BEFORE effectiveCursor (flushed): the writer stores
		// flushed before clearing inFlight, so sequential consistency guarantees
		// that seeing inFlight < cursor makes the preceding flushed store visible.
		delivering := lease.delivering(cursor)
		evictProgressTestHook()
		if cur := lease.effectiveCursor(); !delivering && cur < cursor {
			delete(s.leases, lid)
			if lease.expires.IsZero() {
				s.evicted[lid] = true
			}
			log.WithFields(log.Fields{"native_session_id": id, "cursor": cur}).Warn("provider supervisor: lease fell behind the retention cap; consumer must refresh its snapshot")
		}
	}
}

// pruneCut is how many leading records of p are prunable.
func pruneCut(p *sessionSpool, minimum uint64) int {
	// Retain whole turns (including part initialization), never a suffix.
	if p.ack == 0 || p.ack > minimum || len(p.pending) != 0 {
		return 0
	}
	// Every stream prunes after each batch, mostly mid-turn with nothing
	// acknowledged left. Skip scanning the open turn for late resolutions.
	if len(p.records) == 0 || p.records[0].Sequence > p.ack {
		return 0
	}
	// A prompt resolved after its turn was acknowledged keeps its ask:
	// a consumer replaying the resolution needs the asked metadata.
	late := map[string]bool{}
	for _, rec := range p.since(p.ack) {
		if id := resolvedID(rec.Event); id != "" {
			late[id] = true
		}
	}
	cut := 0
	for cut < len(p.records) && p.records[cut].Sequence <= p.ack && !late[askedID(p.records[cut].Event)] {
		cut++
	}
	return cut
}

// pruneSession drops p's prunable head. Called with s.mu held.
func (s *Supervisor) pruneSession(id string, p *sessionSpool) {
	minimum := s.floor(id)
	cut := pruneCut(p, minimum)
	// Only leases hold acknowledged turns: past the cap, they yield.
	if len(p.records)-cut > retainLimit && p.ack > minimum && pruneCut(p, p.ack) > cut {
		s.evictBehind(id, p.ack)
		cut = pruneCut(p, s.floor(id))
	}
	if cut != 0 {
		p.records = append([]record(nil), p.records[cut:]...) // release the head
	}
}
