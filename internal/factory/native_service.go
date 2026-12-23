// Package factory implements the Factory domain: Work Epics, Issues, Formulas,
// planning, dispatch and delivery. Its tables live in internal/state.
package factory

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/factory/model"
	"github.com/sirupsen/logrus"
)

func (s *NativeService) Start(ctx context.Context) error {
	s.planningMu.Lock()
	defer s.planningMu.Unlock()
	if s.planning == nil {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	attempts, err := s.store.ListFactoryAttempts(ctx, "")
	if err != nil {
		return err
	}
	for _, attempt := range attempts {
		if attempt.Phase == model.FactoryAttemptTerminal {
			continue
		}
		if attempt.FrozenPolicy.Profile == "factory-implement/v1" {
			{
				paused, err := s.store.IsFactoryAttemptRecoveryPaused(ctx, attempt.ID)
				if err != nil {
					return err
				}
				if paused {
					continue
				}
			}
			if s.implementation == nil {
				continue
			}
			if attempt.Phase == model.FactoryAttemptActive && attempt.FrozenPolicy.DeliveryRemoteRepo == "" {
				if err := s.implementation.StopImplementationSession(context.WithoutCancel(ctx), attempt.Session); err != nil {
					continue
				}
				if _, err := s.store.FailFactoryAttempt(ctx, attempt.ID, model.FactoryAttemptFailure{Type: "delivery_migration", Message: "Implementation attempt predates shared delivery"}, time.Now()); err != nil {
					return fmt.Errorf("migrate Implementation attempt: %w", err)
				}
				continue
			}
			if attempt.Phase == model.FactoryAttemptStopping {
				if err := s.implementation.StopImplementationSession(context.WithoutCancel(ctx), attempt.Session); err != nil {
					continue
				}
			}
			if attempt.Phase == model.FactoryAttemptActive && attempt.Session.ID != "" {
				alive, err := s.implementation.ProbeImplementationSession(ctx, attempt.Session)
				if err != nil || alive {
					continue
				}
			}
			_, err := s.store.FailFactoryAttempt(ctx, attempt.ID, model.FactoryAttemptFailure{Type: "interrupted_startup", Message: "Implementation Session was not durably available after restart"}, time.Now())
			if err != nil {
				return fmt.Errorf("recover Implementation attempt: %w", err)
			}
			continue
		}
		if attempt.FrozenPolicy.Profile != planningProfile {
			continue
		}
		issues, err := s.store.ListFactoryIssues(ctx, attempt.EpicID)
		if err != nil {
			return err
		}
		isPlan := false
		for _, issue := range issues {
			if issue.ID == attempt.WorkID && issue.Kind == "plan" {
				isPlan = true
				break
			}
		}
		if !isPlan {
			continue
		}
		if attempt.Phase == model.FactoryAttemptActive && attempt.Session.ID != "" && attempt.Session.Platform != "" {
			alive, err := s.planning.ProbePlanningSession(ctx, attempt.Session)
			if err != nil || alive {
				continue
			}
		}
		failureType := "interrupted_startup"
		{
			if _, scopeExpansion, gateErr := s.store.GetFactoryProjectRequestGateForPlan(ctx, attempt.WorkID); gateErr != nil {
				return gateErr
			} else if scopeExpansion {
				failureType = "scope_interrupted_startup"
			}
		}
		if _, err := s.store.FailFactoryAttempt(ctx, attempt.ID, model.FactoryAttemptFailure{Type: failureType, Message: "Planning Session was not durably available after restart"}, time.Now()); err != nil {
			return fmt.Errorf("recover Planning attempt: %w", err)
		}
	}
	s.ResumeDispatch()
	return nil
}

// ResumeDispatch restarts a dispatch loop halted by StopDispatch without
// rerunning Start's recovery, which must not race live attempts.
func (s *NativeService) ResumeDispatch() {
	if s.implementation == nil {
		return
	}
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()
	if s.dispatchHalt != nil || s.manualDispatch {
		return
	}
	select {
	case <-s.stop:
		return // closed
	default:
	}
	halt, done := make(chan struct{}), make(chan struct{})
	s.dispatchHalt, s.dispatchDone = halt, done
	go func() {
		defer close(done)
		s.runDispatch(halt, factoryDispatchRecoveryInterval)
	}()
}

// StopDispatch halts the dispatch loop and waits for an in-flight pass, so
// no new work starts after it returns. Running sessions are left alone.
func (s *NativeService) StopDispatch() {
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()
	halt, done := s.dispatchHalt, s.dispatchDone
	if halt != nil {
		close(halt)
		<-done
		s.dispatchHalt, s.dispatchDone = nil, nil
	}
}

func (s *NativeService) runDispatch(halt <-chan struct{}, recoveryInterval time.Duration) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-s.stop:
		case <-ctx.Done():
		}
		cancel()
	}()
	timer := time.NewTimer(0) // Reconcile persisted work immediately after startup.
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
		case <-s.dispatchWake:
		case <-halt:
			return
		case <-s.stop:
			return
		}
		var delay time.Duration
		if err := s.dispatch(ctx, halt); err != nil {
			if ctx.Err() != nil {
				return
			}
			logrus.WithError(err).Error("Factory dispatch failed")
			delay = min(recoveryInterval, factoryDispatchRetryInterval)
		} else {
			delay = s.nextDispatchDelay(ctx, recoveryInterval)
		}
		timer.Reset(delay)
	}
}
func (s *NativeService) Close() {
	s.closeOnce.Do(func() {
		// Cancel admitted work before joining a concurrent StopDispatch, which
		// holds dispatchMu until that work finishes.
		close(s.stop)
		s.StopDispatch()
		s.dispatchWG.Wait()
	})
}
func (*NativeService) Status(context.Context) Status {
	return Status{Health: HealthHealthy, Idle: true, DispatchOwner: true, Dispatch: []DispatchItem{}}
}

func (s *NativeService) GetCapacityPolicy(ctx context.Context) (CapacityPolicy, error) {
	return s.store.GetFactoryCapacityPolicy(ctx)
}

func (s *NativeService) SetCapacityPolicy(ctx context.Context, policy CapacityPolicy) (CapacityPolicy, error) {
	if err := validateCapacityPolicy(policy); err != nil {
		return CapacityPolicy{}, err
	}
	if s.projects == nil && len(policy.ProjectOverrides) != 0 {
		return CapacityPolicy{}, ErrProjectNotLocalGit
	}
	canonical := make(map[string]int, len(policy.ProjectOverrides))
	for project, capacity := range policy.ProjectOverrides {
		root, err := s.canonicalProject(ctx, project)
		if err != nil {
			return CapacityPolicy{}, err
		}
		if existing, exists := canonical[root]; exists && existing != capacity {
			return CapacityPolicy{}, fmt.Errorf("%w: factory project override aliases disagree", ErrInvalidRequest)
		}
		canonical[root] = capacity
	}
	policy.ProjectOverrides = canonical
	if err := s.store.SetFactoryCapacityPolicy(ctx, policy); err != nil {
		return CapacityPolicy{}, err
	}
	s.wakeDispatch()
	return policy, nil
}

func validateCapacityPolicy(policy CapacityPolicy) error {
	for _, capacity := range append([]int{policy.GlobalCapacity, policy.ProjectCapacity}, mapValues(policy.ProjectOverrides)...) {
		if capacity < 1 || capacity > maxCapacity {
			return fmt.Errorf("%w: factory capacity must be between 1 and %d", ErrInvalidRequest, maxCapacity)
		}
	}
	return nil
}

func mapValues(values map[string]int) []int {
	result := make([]int, 0, len(values))
	for _, value := range values {
		result = append(result, value)
	}
	return result
}

func (s *NativeService) canonicalProject(ctx context.Context, path string) (string, error) {
	if !filepath.IsAbs(path) || s.projects == nil {
		return "", ErrProjectNotLocalGit
	}
	project, err := s.projects.ResolveLocalProject(ctx, path)
	if err != nil || !filepath.IsAbs(project) {
		return "", fmt.Errorf("%w: %w", ErrProjectNotLocalGit, err)
	}
	project = filepath.Clean(project)
	if strings.ContainsAny(project, "*?[") {
		return "", fmt.Errorf("%w: project paths cannot contain wildcards", ErrInvalidRequest)
	}
	return project, nil
}
