package provider

import (
	"context"
	"fmt"
	"strings"
	"sync"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// SupervisorSlot manages a single attached supervisor adapter with its rules,
// event handler, session event sink and headless WatchEvents stream.
type SupervisorSlot struct {
	ExpectedID platforms.ID
	Rules      *Rules
	LogPrefix  string
	ClosedErr  error
	// Successor ensures the current supervisor, for a turn that a replaced one
	// refused. Set it before the first Attach.
	Successor func(context.Context) (*Adapter, error)

	mu               sync.Mutex
	adapter          *Adapter
	endpoint         string
	draining, closed bool
	watch            context.Context
	unwatch          context.CancelFunc
	handler          func(providerprotocol.Event)
	sink             platforms.SessionEventSink
	wg               sync.WaitGroup
}

func (s *SupervisorSlot) Attach(ctx context.Context, endpoint string, draining, compatible bool) (*Adapter, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, s.closedErr()
	}
	if s.adapter != nil && s.endpoint == endpoint && s.draining == draining {
		a := s.adapter
		s.mu.Unlock()
		return a, nil
	}
	s.mu.Unlock()
	connect := New
	if !compatible {
		connect = NewDraining
	}
	a, err := connect(ctx, strings.TrimPrefix(endpoint, "unix://"))
	if err != nil {
		return nil, err
	}
	if s.ExpectedID != "" && a.ID() != s.ExpectedID {
		a.Close()
		return nil, fmt.Errorf("unexpected provider at %s supervisor socket", s.LogPrefix)
	}
	if s.Rules != nil {
		a.SetRules(s.Rules)
	}
	a.SetSuccessor(s.Successor)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.closed:
		a.Close()
		return nil, s.closedErr()
	case s.adapter != nil && s.endpoint == endpoint && s.draining == draining:
		a.Close()
		return s.adapter, nil
	}
	a.SetSessionEventSink(s.sink)
	if s.handler != nil {
		a.SetEventHandler(s.handler)
	}
	old, unwatch := s.adapter, s.unwatch
	s.adapter, s.endpoint, s.draining, s.unwatch = a, endpoint, draining, nil
	if unwatch != nil {
		unwatch()
	}
	if old != nil {
		old.Close()
	}
	s.startWatchLocked()
	return a, nil
}

func (s *SupervisorSlot) closedErr() error {
	if s.ClosedErr != nil {
		return s.ClosedErr
	}
	return context.Canceled
}

func (s *SupervisorSlot) startWatchLocked() bool {
	if s.watch == nil || s.adapter == nil || s.unwatch != nil {
		return false
	}
	ctx, cancel := context.WithCancel(s.watch)
	a := s.adapter
	s.unwatch = cancel
	s.wg.Go(func() {
		if err := a.WatchEvents(ctx); err != nil && ctx.Err() == nil {
			log.WithError(err).WithField("platform", a.ID()).Warnf("%s: headless event stream ended", s.LogPrefix)
		}
	})
	return true
}

func (s *SupervisorSlot) Current() *Adapter {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.adapter
}

func (s *SupervisorSlot) Serving() *Adapter {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.draining {
		return nil
	}
	return s.adapter
}

func (s *SupervisorSlot) State() (adapter *Adapter, endpoint string, draining, closed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.adapter, s.endpoint, s.draining, s.closed
}

func (s *SupervisorSlot) SetAdapter(a *Adapter) *Adapter {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.adapter
	s.adapter = a
	return prev
}

func (s *SupervisorSlot) SetDraining(draining bool) {
	s.mu.Lock()
	s.draining = draining
	s.mu.Unlock()
}

func (s *SupervisorSlot) SetEventHandler(fn func(providerprotocol.Event)) {
	s.mu.Lock()
	s.handler = fn
	a := s.adapter
	s.mu.Unlock()
	if a != nil {
		a.SetEventHandler(fn)
	}
}

func (s *SupervisorSlot) SetSessionEventSink(sink platforms.SessionEventSink) {
	s.mu.Lock()
	s.sink = sink
	a := s.adapter
	s.mu.Unlock()
	if a != nil {
		a.SetSessionEventSink(sink)
	}
}

func (s *SupervisorSlot) WatchEvents(ctx, stopCtx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return context.Canceled
	}
	s.watch = ctx
	s.startWatchLocked()
	s.mu.Unlock()
	if stopCtx == nil {
		<-ctx.Done()
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-stopCtx.Done():
		return stopCtx.Err()
	}
}

func (s *SupervisorSlot) BeginClose() (*Adapter, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	first := !s.closed
	s.closed = true
	a := s.adapter
	s.adapter, s.endpoint = nil, ""
	if s.unwatch != nil {
		s.unwatch()
		s.unwatch = nil
	}
	return a, first
}

func (s *SupervisorSlot) Go(fn func()) { s.wg.Go(fn) }
func (s *SupervisorSlot) Wait()        { s.wg.Wait() }

func (s *SupervisorSlot) LiveStatus(id string) *platforms.LiveState {
	if a := s.Current(); a != nil {
		return a.LiveStatus(id)
	}
	return nil
}
func (s *SupervisorSlot) ListPermissions(ctx context.Context, id string) ([]platforms.LivePrompt, error) {
	if a := s.Current(); a != nil {
		return a.ListPermissions(ctx, id)
	}
	return nil, nil
}
func (s *SupervisorSlot) ListQuestions(ctx context.Context, id string) ([]platforms.LivePrompt, error) {
	if a := s.Current(); a != nil {
		return a.ListQuestions(ctx, id)
	}
	return nil, nil
}
func (s *SupervisorSlot) RefreshPermissions(ctx context.Context, id string) ([]platforms.LivePrompt, error) {
	if a := s.Current(); a != nil {
		return a.RefreshPermissions(ctx, id)
	}
	return nil, nil
}
func (s *SupervisorSlot) Abort(ctx context.Context, req platforms.AbortRequest) error {
	if a := s.Current(); a != nil {
		return a.Abort(ctx, req)
	}
	return nil
}
