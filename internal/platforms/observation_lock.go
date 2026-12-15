package platforms

import "sync"

// ObservationMutex tracks changes to a live cache without holding a lock
// during source discovery, identity lookups or prompt projection.
type ObservationMutex struct {
	sync.RWMutex
	revision uint64
}

func (m *ObservationMutex) Unlock() {
	m.revision++
	m.RWMutex.Unlock()
}

type ObservationSource interface {
	ObservationLocks() []*ObservationMutex
}

// ObserveChanges captures the current cache set. The returned function takes
// read leases only if every cache is still current. Never wait for one cache
// while holding another: a concurrent writer makes maintenance retry instead.
func ObserveChanges(source ObservationSource) func() (release func(), ok bool) {
	versions := map[*ObservationMutex]uint64{}
	for _, m := range source.ObservationLocks() {
		m.RLock()
		versions[m] = m.revision
		m.RUnlock()
	}
	return func() (func(), bool) {
		var held []*ObservationMutex
		release := func() {
			for _, m := range held {
				m.RUnlock()
			}
		}
		for _, m := range source.ObservationLocks() {
			v, ok := versions[m]
			if !ok || !m.TryRLock() {
				release()
				return nil, false
			}
			held = append(held, m)
			if m.revision != v {
				release()
				return nil, false
			}
		}
		if len(held) != len(versions) {
			release()
			return nil, false
		}
		return release, true
	}
}
