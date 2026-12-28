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

func TestContinuesFollowsTheIdleEdge(t *testing.T) {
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
			sessions.calls = func() { undecided = m.Continues(t.Context(), "opencode", "s1", message) }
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
			if got := m.Continues(t.Context(), "opencode", "s1", message); got != tt.want {
				t.Fatalf("Continues = %v, want %v", got, tt.want)
			}
			if m.Continues(t.Context(), "claudecode", "s1", db.Message{ID: "m1", Data: []byte(`{}`)}) {
				t.Fatal("another platform's session continues")
			}
		})
	}
}

// Polls can see the failure before its idle edge does. A lost edge or a
// continuation that never starts only delays the failure.
func TestContinuesHoldIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewModule(Deps{Sessions: func() Sessions { return fallSessions{model: "q/next", ok: true} }})
		message := db.Message{ID: "m1", Data: []byte(quotaFailure)}
		if !m.Continues(t.Context(), "opencode", "s1", message) {
			t.Fatal("failure reported before its idle edge was handled")
		}
		time.Sleep(continuationGrace)
		if m.Continues(t.Context(), "opencode", "s1", message) {
			t.Fatal("a lost idle edge hid the failure")
		}
	})
}

// A turn ocman aborted to switch models carries an abort, not a quota error.
func TestContinuesAfterParkedAbort(t *testing.T) {
	m := NewModule(Deps{Sessions: func() Sessions { return fallSessions{model: "q/next", ok: true} }})
	aborted := db.Message{ID: "m1", Data: []byte(`{"role":"assistant","error":{"name":"MessageAbortedError"}}`)}
	if m.Continues(t.Context(), "opencode", "s1", aborted) {
		t.Fatal("a user's abort was held")
	}
	m.fallAborted.Store(fallKey("opencode", "s1"), "p")
	if !m.Continues(t.Context(), "opencode", "s1", aborted) {
		t.Fatal("an abort for a model switch was not held")
	}
	if NewModule(Deps{}).Continues(t.Context(), "opencode", "s1", db.Message{ID: "m1", Data: []byte(quotaFailure)}) {
		t.Fatal("held without a sessions service")
	}
}
