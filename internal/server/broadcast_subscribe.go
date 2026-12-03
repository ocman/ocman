package server

import (
	"fmt"
	"sync"
)

// --- Subscription admission ---
//
// Every publication fans out under the hub's publish lock — including
// per-subscriber last-write-wins merges of parked ocman.session.changed
// payloads — so each broadcast costs O(subscribers + parked keys). An
// uncapped hub lets a reconnect-storm client grow goroutines, channels
// and parked state without bound while every broadcast pays for it.
// New untrusted subscriptions are therefore rejected at subscribe time
// past maxBroadcastSubscribers; live subscribers are never evicted.

// maxBroadcastSubscribers is the admission threshold for new
// subscriptions, measured against current hub membership (browser
// /api/events clients plus the server's own internal streams). It
// bounds admission, not absolute totals — internal fixed-size streams
// register uncapped — but internal membership is fixed once hosts are
// connected, so in practice it also bounds the total. One browser tab
// holds exactly one connection (the frontend shares a reference-counted
// EventSource per tab), so realistic multi-tab and mobile usage sits in
// the single digits; 64 matches the client-activity endpoint's
// maxClientActivityClients precedent and leaves room for shared
// instances while bounding worst-case fan-out.
const maxBroadcastSubscribers = 64

// newSub builds a subscriber and its idempotent unsubscribe func. The
// channel is buffered so a brief consumer stall doesn't immediately
// drop events. Registration is the caller's job.
func (h *broadcastHub) newSub() (*broadcastSub, func()) {
	sub := &broadcastSub{
		ch:      make(chan broadcastEvent, 16),
		wake:    make(chan struct{}, 1),
		pending: make(map[string]broadcastEvent),
	}
	var once sync.Once
	unsub := func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs, sub)
			h.mu.Unlock()
			sub.mu.Lock()
			sub.closed = true
			sub.mu.Unlock()
			close(sub.ch)
		})
	}
	return sub, unsub
}

// subscribe registers a new subscriber and returns it plus an
// unsubscribe func. This is the server-internal entry point: exempt
// from the cap because its callers are fixed-size (one remote
// invalidation stream per connected host). Untrusted entry points must
// use subscribeLimited.
func (h *broadcastHub) subscribe() (*broadcastSub, func()) {
	sub, unsub := h.newSub()
	h.mu.Lock()
	h.subs[sub] = struct{}{}
	h.mu.Unlock()
	return sub, unsub
}

// subscribeLimited is subscribe for untrusted entry points: once the
// hub holds maxBroadcastSubscribers subscribers, new ones are rejected
// with an error naming the cap. The check and the registration share
// the membership lock, so concurrent subscribes can never race past
// the cap, and a rejection consumes no slot.
func (h *broadcastHub) subscribeLimited() (*broadcastSub, func(), error) {
	sub, unsub := h.newSub()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) >= maxBroadcastSubscribers {
		return nil, nil, fmt.Errorf("too many event subscribers: maximum is %d", maxBroadcastSubscribers)
	}
	h.subs[sub] = struct{}{}
	return sub, unsub, nil
}
