package queuemod

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state/statetest"
)

const quotaFailure = `{"role":"assistant","providerID":"p","error":{"name":"APIError","data":{"statusCode":429}}}`

type failedPlatform struct {
	lifecyclePlatform
	data string
}

func (p failedPlatform) Session(context.Context, string, int, int) (*platforms.SessionDetail, error) {
	return &platforms.SessionDetail{Messages: []db.Message{{ID: "m1", Data: []byte(p.data)}}}, nil
}

type fallSessions struct {
	Sessions
	model string
	ok    bool
	calls func()
}

func (s fallSessions) Fallthrough(context.Context, string, string) (string, time.Time, bool) {
	if s.calls != nil {
		s.calls()
	}
	return s.model, time.Now().Add(time.Hour), s.ok
}
func (fallSessions) RecordCooldown(context.Context, string, time.Duration) {}

func TestContinuationFollowsTheIdleEdge(t *testing.T) {
	for _, tt := range []struct {
		name, data, model string
		ok                bool
		sendErr           error
		want              bool
	}{
		{"next model accepted", quotaFailure, "q/next", true, nil, true},
		{"next model refused", quotaFailure, "q/next", true, errors.New("refused"), false},
		{"models exhausted", quotaFailure, "", true, nil, false},
		{"fallthrough off", quotaFailure, "", false, nil, false},
		{"not a quota failure", `{"role":"assistant","error":{"name":"APIError","data":{"statusCode":500}}}`, "q/next", true, nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var m *Module
			message := db.Message{ID: "m1", Data: []byte(tt.data)}
			undecided := false
			sessions := fallSessions{model: tt.model, ok: tt.ok}
			sessions.calls = func() { undecided, _ = m.Continuation(t.Context(), "opencode", "s1", message) }
			m = NewModule(Deps{
				Store: statetest.Open(t), Sessions: func() Sessions { return sessions },
				Adapter: func(context.Context, string, string) (platforms.Platform, bool) {
					return failedPlatform{data: tt.data}, true
				},
				PrepareSend: func(context.Context, string, platforms.SendMessageRequest) (func(context.Context) error, error) {
					return func(context.Context) error { return tt.sendErr }, nil
				},
				SendNow:   func(context.Context, string, platforms.SendMessageRequest) error { return tt.sendErr },
				Broadcast: func(string, []byte) {}, SessionChanged: func(string, string) {},
			})
			m.OnSessionIdle("opencode", "s1")
			if err := m.Drain(t.Context()); err != nil {
				t.Fatal(err)
			}
			if tt.data == quotaFailure && !undecided {
				t.Fatal("failure was final while the flush was still deciding")
			}
			got, quota := m.Continuation(t.Context(), "opencode", "s1", message)
			if got != tt.want || quota != (tt.data == quotaFailure) {
				t.Fatalf("Continuation = %v %v, want %v", got, quota, tt.want)
			}
			if held, _ := m.Continuation(t.Context(), "claudecode", "s1", db.Message{ID: "m1", Data: []byte(`{}`)}); held {
				t.Fatal("another platform's session continues")
			}
		})
	}
}

// Polls can see the failure before its idle edge does. A lost edge or a
// continuation that never starts only delays the failure.
func TestContinuationHoldIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewModule(Deps{Sessions: func() Sessions { return fallSessions{model: "q/next", ok: true} }})
		message := db.Message{ID: "m1", Data: []byte(quotaFailure)}
		if held, _ := m.Continuation(t.Context(), "opencode", "s1", message); !held {
			t.Fatal("failure reported before its idle edge was handled")
		}
		time.Sleep(continuationGrace)
		if held, _ := m.Continuation(t.Context(), "opencode", "s1", message); held {
			t.Fatal("a lost idle edge hid the failure")
		}
	})
}

// A turn ocman aborted to switch models carries an abort, not a quota error.
func TestContinuationAfterParkedAbort(t *testing.T) {
	m := NewModule(Deps{Sessions: func() Sessions { return fallSessions{model: "q/next", ok: true} }})
	aborted := db.Message{ID: "m1", Data: []byte(`{"role":"assistant","error":{"name":"MessageAbortedError"}}`)}
	if held, _ := m.Continuation(t.Context(), "opencode", "s1", aborted); held {
		t.Fatal("a user's abort was held")
	}
	m.fallAborted.Store(fallKey("opencode", "s1"), "p")
	if held, _ := m.Continuation(t.Context(), "opencode", "s1", aborted); !held {
		t.Fatal("an abort for a model switch was not held")
	}
	if held, _ := NewModule(Deps{}).Continuation(t.Context(), "opencode", "s1", db.Message{ID: "m1", Data: []byte(quotaFailure)}); held {
		t.Fatal("held without a sessions service")
	}
}

// When the switch after ocman's own abort fails, only quota still tells the
// turn apart from one a person stopped.
func TestParkedAbortWithoutContinuationIsAQuotaFailure(t *testing.T) {
	const aborted = `{"role":"assistant","error":{"name":"MessageAbortedError"}}`
	message := db.Message{ID: "m1", Data: []byte(aborted)}
	m := NewModule(Deps{
		Store: statetest.Open(t), Sessions: func() Sessions { return fallSessions{ok: true} },
		Adapter: func(context.Context, string, string) (platforms.Platform, bool) {
			return failedPlatform{data: aborted}, true
		},
		Broadcast: func(string, []byte) {}, SessionChanged: func(string, string) {},
	})
	m.fallAborted.Store(fallKey("opencode", "s1"), "p")
	if held, quota := m.Continuation(t.Context(), "opencode", "s1", message); held || !quota {
		t.Fatalf("before the idle edge = %v %v", held, quota)
	}
	m.OnSessionIdle("opencode", "s1")
	if err := m.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if held, quota := m.Continuation(t.Context(), "opencode", "s1", message); held || !quota {
		t.Fatalf("after the idle edge = %v %v", held, quota)
	}
	m.OnSessionIdle("opencode", "s1") // a later turn a person stopped
	if held, quota := m.Continuation(t.Context(), "opencode", "s1", message); held || quota {
		t.Fatalf("a user's abort = %v %v", held, quota)
	}
}

// An edge that could not read the message still covers it, but never the
// session's next turn.
func TestContinuationWithUnreadMessageCoversOneTurn(t *testing.T) {
	m := NewModule(Deps{Sessions: func() Sessions { return nil }})
	m.expectContinuation("opencode", "s1", "", "p")
	for _, tt := range []struct {
		id, data string
		quota    bool
	}{
		{"m0", `{"role":"assistant","finish":"stop"}`, false},
		{"m1", `{"role":"assistant","error":{"name":"MessageAbortedError"}}`, true},
		{"m2", `{"role":"assistant","error":{"name":"MessageAbortedError"}}`, false},
	} {
		if _, quota := m.Continuation(t.Context(), "opencode", "s1", db.Message{ID: tt.id, Data: []byte(tt.data)}); quota != tt.quota {
			t.Fatalf("%s quota = %v", tt.id, quota)
		}
	}
	m.settleContinuation(t.Context(), queueFlush{platformID: "opencode", sessionID: "s1"})
	if held, _ := m.Continuation(t.Context(), "opencode", "s1", db.Message{ID: "m1"}); held {
		t.Fatal("the settled turn is still held")
	}
}
