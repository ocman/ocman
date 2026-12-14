// Package notifications delivers OS notifications without an open browser page.
package notifications

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

type Notification struct {
	Title      string `json:"title"`
	Body       string `json:"body"`
	URL        string `json:"url"`
	Tag        string `json:"tag"`
	Kind       string `json:"kind"`
	BadgeCount int    `json:"badgeCount"` // Deprecated: always zero for older workers.
	Badge      bool   `json:"badge"`
}

// Key identifies a prompt request or the final assistant message, not a poll.
type Candidate struct {
	Key          string
	Notification Notification
}

type Deps struct {
	Store    *state.DB
	Snapshot func(context.Context) ([]Candidate, error)
	// Relevant must read current state for the requested event keys. A read
	// failure must return an error, not an empty result (which drops alerts).
	Relevant func(context.Context, map[string]bool) (map[string]bool, error)
}

type Module struct {
	d        Deps
	store    store
	client   *http.Client
	baseline map[string]bool
	// snapshotMu serializes checks with priming the baseline on subscribe.
	snapshotMu sync.Mutex
	// wake holds at most one pending Wake, so a burst of events queues a
	// single snapshot.
	wake           chan struct{}
	wakeDelay      time.Duration
	minSnapshotGap time.Duration
}

const (
	// snapshotBackstop catches changes whose event was lost or that no event
	// reports, such as a silently dead upstream stream.
	snapshotBackstop = 2 * time.Minute
	// deliveryInterval paces delivery retries; each snapshot also wakes it.
	deliveryInterval = 10 * time.Second
	// defaultWakeDelay lets one event burst settle into a single snapshot.
	defaultWakeDelay = 750 * time.Millisecond
	// defaultMinSnapshotGap bounds snapshots while sessions stream changes.
	defaultMinSnapshotGap = time.Second
)

func New(d Deps) *Module {
	m := &Module{d: d, client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		wake: make(chan struct{}, 1), wakeDelay: defaultWakeDelay, minSnapshotGap: defaultMinSnapshotGap}
	if d.Store != nil {
		m.store.db = d.Store.SQL()
	}
	return m
}

func (*Module) Name() string { return "notifications" }

func (m *Module) Routes(r module.Router) {
	r.Setting("GET /api/settings/notification-badge", m.badgeSettings)
	r.Setting("POST /api/settings/notification-badge", m.badgeSettings)
	r.Handle("GET /api/notifications/push-key", m.publicKey)
	r.Handle("POST /api/notifications/subscribe", m.subscribe)
	r.Handle("POST /api/notifications/subscription", m.subscriptionStatus)
	r.Handle("POST /api/notifications/unsubscribe", m.unsubscribe)
}

func (m *Module) Run(ctx context.Context) {
	m.run(ctx, snapshotBackstop, deliveryInterval)
}

// Wake asks for a snapshot soon because session state that can raise a
// notification may have changed. It never blocks; wakes arriving before the
// snapshot runs merge into it. The periodic backstop still runs, so a lost
// wake delays a notification instead of dropping it.
func (m *Module) Wake() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// WakePending reports whether a Wake is waiting for the snapshot loop.
func (m *Module) WakePending() bool { return len(m.wake) > 0 }

func (m *Module) run(ctx context.Context, snapshotEvery, deliverEvery time.Duration) {
	if m.store.db == nil {
		return
	}
	deliveryWake := make(chan struct{}, 1)
	var workers sync.WaitGroup
	workers.Go(func() { m.runDelivery(ctx, deliverEvery, deliveryWake) })
	defer workers.Wait()
	m.runSnapshots(ctx, snapshotEvery, deliveryWake)
}

func (m *Module) runDelivery(ctx context.Context, interval time.Duration, wake <-chan struct{}) {
	defer module.StopSchedule(ctx, "web-push-delivery")
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
		}
		module.Scheduled(ctx, "web-push-delivery", interval, func(ctx context.Context) {
			if err := m.deliver(ctx); err != nil && ctx.Err() == nil {
				module.ReportError(ctx, errors.New("web notification delivery failed"))
				log.WithError(err).Warn("delivering Web Push notifications")
			}
		})
	}
}

// primeBaseline records the current alerts as the baseline when there is
// none, so an alert raised after the first device subscribes is compared
// against it rather than absorbed as history by the next check.
func (m *Module) primeBaseline(ctx context.Context) error {
	m.snapshotMu.Lock()
	defer m.snapshotMu.Unlock()
	if m.baseline != nil {
		return nil
	}
	candidates, err := m.d.Snapshot(ctx)
	if err != nil {
		return err
	}
	m.baseline = make(map[string]bool, len(candidates))
	for _, c := range candidates {
		m.baseline[c.Key] = true
	}
	return nil
}

func (m *Module) tick(ctx context.Context) error {
	m.snapshotMu.Lock()
	defer m.snapshotMu.Unlock()
	n, err := m.store.count(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		m.baseline = nil
		return nil
	}
	candidates, err := m.d.Snapshot(ctx)
	if err != nil {
		return err
	}
	next := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		next[c.Key] = true
		// First snapshot is a baseline, never a flood of historical sessions.
		if m.baseline != nil && !m.baseline[c.Key] {
			if err := m.store.enqueue(ctx, c); err != nil {
				return err
			}
		}
	}
	m.baseline = next
	return nil
}
