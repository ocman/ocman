package provider

import (
	"errors"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/sirupsen/logrus"
)

const (
	// The headless stream carries permission prompts and the idle edges that
	// drain queues, so the first retry is quick and the longest wait is short.
	streamRetryMin = 250 * time.Millisecond
	streamRetryMax = 4 * time.Second
	// streamStable is how long a stream must stay open to count as working. A
	// stream that connects only to reject its first event does not, however
	// long that event takes to fail.
	streamStable = 2 * time.Second
	// streamLogEvery limits how often an unchanged failure is logged again.
	streamLogEvery = 5 * time.Minute
	// liveStateGrace is how long cached live state outlives its stream. It
	// spans an ordinary reconnect, so status does not flicker.
	liveStateGrace = 5 * time.Second
)

var errStreamClosed = errors.New("provider closed the event stream")

// streamHealth tracks one adapter's headless stream across reconnects. It
// decides the retry delay and what is worth a log line: a failure when it
// first appears or changes, then occasionally, and its recovery.
type streamHealth struct {
	fields    log.Fields
	now       func() time.Time
	onWorking func()

	mu       sync.Mutex
	delay    time.Duration
	failure  string // the last logged failure, empty while healthy
	loggedAt time.Time
	cursor   uint64
}

// streamAttempt follows one stream. Its methods accept nil, for streams whose
// health nobody tracks, and run on the goroutine that reads the stream.
type streamAttempt struct {
	health   *streamHealth
	opened   time.Time
	timer    *time.Timer
	checked  chan struct{}
	applying atomic.Bool // an event is being applied and can still fail
	stable   atomic.Bool
}

func (s *streamAttempt) connected() {
	if s == nil {
		return
	}
	s.opened = time.Now()
	s.timer = time.AfterFunc(streamStable, func() {
		defer close(s.checked)
		if !s.applying.Load() {
			s.stable.Store(true)
			s.health.working()
		}
	})
}

func (s *streamAttempt) apply() {
	if s != nil {
		s.applying.Store(true)
	}
}

// applied ends the outage: the cached state now includes something new. The
// log and the retry delay still wait for a stream that also stays open.
func (s *streamAttempt) applied() {
	if s == nil {
		return
	}
	s.applying.Store(false)
	if time.Since(s.opened) >= streamStable && s.stable.CompareAndSwap(false, true) {
		s.health.working()
	} else if s.health.onWorking != nil {
		s.health.onWorking()
	}
}

// watch runs one stream attempt and reports whether it stayed open long
// enough to count as working.
func (h *streamHealth) watch(stream func(*streamAttempt) error) (stable bool, err error) {
	attempt := &streamAttempt{health: h, checked: make(chan struct{})}
	err = stream(attempt)
	if attempt.timer != nil && !attempt.timer.Stop() {
		<-attempt.checked
	}
	return attempt.stable.Load(), err
}

// working records that the stream has proved itself, by staying open without
// being stuck on an event.
func (h *streamHealth) working() {
	if h.onWorking != nil {
		h.onWorking()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.delay = 0
	if h.failure != "" {
		h.failure = ""
		log.WithFields(h.fields).Info("headless event stream recovered")
	}
}

// ended records the end of a stream attempt, at the cursor it reached, and
// returns how long to wait before the next one.
func (h *streamHealth) ended(err error, cursor uint64, stable bool) time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	if stable || cursor != h.cursor {
		h.delay = 0
	}
	h.cursor = cursor
	if err == nil && !stable {
		err = errStreamClosed
	}
	if request := (*url.Error)(nil); errors.As(err, &request) {
		err = request.Err // without the request URL, whose query is not logged
	}
	if err != nil {
		now := h.now()
		if err.Error() != h.failure || now.Sub(h.loggedAt) >= streamLogEvery {
			h.failure, h.loggedAt = err.Error(), now
			log.WithFields(h.fields).WithField("cursor", cursor).WithError(err).Warn("headless event stream failed; retrying")
		}
	}
	h.delay = min(max(h.delay*2, streamRetryMin), streamRetryMax)
	return h.delay
}
