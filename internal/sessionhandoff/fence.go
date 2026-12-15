package sessionhandoff

import (
	"cmp"
	"context"
	"sync"
	"time"
)

// admission counts queue admissions and deliveries in flight for one
// conversation. drained closes when the last one ends.
type admission struct {
	n       int
	drained chan struct{}
}

// Admit fences one queue admission or delivery for the conversation keyed by
// key: its root, or the execution ID before a first switch, which becomes the
// root. It refuses with ErrSwitching while a switch is stopping work, and a
// switch waits for every admission to end. Hold the fence from reading the
// binding through the durable receipt, so a queued row is written, sent and
// dequeued under one binding.
func (m *Module) Admit(key string) (func(), error) {
	m.admitMu.Lock()
	defer m.admitMu.Unlock()
	if _, busy := m.switching.Load(key); busy {
		return nil, ErrSwitching
	}
	if m.admitted == nil {
		m.admitted = map[string]*admission{}
	}
	a := m.admitted[key]
	if a == nil {
		a = &admission{drained: make(chan struct{})}
		m.admitted[key] = a
	}
	a.n++
	var once sync.Once
	return func() {
		once.Do(func() {
			m.admitMu.Lock()
			defer m.admitMu.Unlock()
			if a.n--; a.n == 0 {
				close(a.drained)
				delete(m.admitted, key)
			}
		})
	}, nil
}

// beginSwitch refuses new admissions for key and waits for those in flight,
// so no queued row is written or delivered on the binding being retired.
func (m *Module) beginSwitch(ctx context.Context, key string) (func(), error) {
	m.admitMu.Lock()
	m.switching.Store(key, true)
	var drained chan struct{}
	if a := m.admitted[key]; a != nil {
		drained = a.drained
	}
	m.admitMu.Unlock()
	end := func() {
		m.admitMu.Lock()
		defer m.admitMu.Unlock()
		m.switching.Delete(key)
	}
	if drained == nil {
		return end, nil
	}
	timer := time.NewTimer(cmp.Or(m.settle, settleTimeout))
	defer timer.Stop()
	select {
	case <-drained:
		return end, nil
	case <-ctx.Done():
		end()
		return nil, ctx.Err()
	case <-timer.C:
		end()
		return nil, unavailable("A queued follow-up is still being delivered. Retry the switch in a moment.")
	}
}
