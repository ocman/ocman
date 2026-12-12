package providersupervisor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func ValidatePermissionReply(reply string) error {
	if reply != "once" && reply != "always" && reply != "reject" {
		return WithStatus(http.StatusBadRequest, errors.New("reply must be once, always or reject"))
	}
	return nil
}

func PromptEvent(kind string, props map[string]any) providerprotocol.Event {
	data, _ := json.Marshal(props)
	return providerprotocol.Event{Type: kind, Properties: data}
}

func PromptCancelEvent(sessionID, requestID string, question bool) providerprotocol.Event {
	if question {
		return PromptEvent("question.rejected", map[string]any{"sessionID": sessionID, "requestID": requestID})
	}
	return PromptEvent("permission.replied", map[string]any{"sessionID": sessionID, "requestID": requestID, "reply": "reject", "reason": "cancelled"})
}

type Prompt struct {
	ID, SessionID string
	Question      bool
	Props         map[string]any
	Meta          any
	Resolved      chan struct{}
	Deliver       func(any) error

	answering, cancelled, exited, retrying bool
	reply                                  *providerprotocol.Event
}

// PromptStore tracks pending prompts, guards concurrent answers, enforces
// idempotent delivery-before-record semantics, and records resolutions to Sup.
type PromptStore struct {
	Sup          *Supervisor
	SupFunc      func() *Supervisor
	PlatformName string
	Done         <-chan struct{}
	RetryDelay   func() time.Duration
	OnRecorded   func(*Prompt)
	OnHook       func(name, id string)

	mu      sync.Mutex
	prompts map[string]*Prompt
}

func (s *PromptStore) supervisor() *Supervisor {
	if s.Sup != nil {
		return s.Sup
	}
	return s.SupFunc()
}

func (s *PromptStore) Ask(eventType string, pr *Prompt) error {
	return s.supervisor().Publish(PromptEvent(eventType, pr.Props), func() { s.Put(pr) })
}

func (s *PromptStore) Put(pr *Prompt) {
	s.mu.Lock()
	if s.prompts == nil {
		s.prompts = map[string]*Prompt{}
	}
	s.prompts[pr.ID] = pr
	s.mu.Unlock()
}

func (s *PromptStore) Delete(id string, pr *Prompt) {
	s.mu.Lock()
	if s.prompts[id] == pr {
		delete(s.prompts, id)
		if pr != nil && pr.Resolved != nil {
			close(pr.Resolved)
		}
	}
	s.mu.Unlock()
}

func (s *PromptStore) Get(id string) *Prompt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prompts[id]
}

func (s *PromptStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.prompts)
}

func (s *PromptStore) Find(pred func(*Prompt) bool) []*Prompt {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Prompt
	for _, pr := range s.prompts {
		if pred(pr) {
			out = append(out, pr)
		}
	}
	return out
}

func (s *PromptStore) Delivered(pr *Prompt) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return pr.reply != nil
}

func (s *PromptStore) Retrying(pr *Prompt) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return pr != nil && pr.retrying
}

func (s *PromptStore) SetAnswering(pr *Prompt, answering bool) {
	s.mu.Lock()
	if pr != nil {
		pr.answering = answering
	}
	s.mu.Unlock()
}

func (s *PromptStore) HasSession(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, pr := range s.prompts {
		if pr.SessionID == sessionID {
			return true
		}
	}
	return false
}

func (s *PromptStore) HasResolving(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, pr := range s.prompts {
		if pr.SessionID == sessionID && !pr.cancelled && !pr.retrying && (pr.reply != nil || pr.answering) {
			return true
		}
	}
	return false
}

func (s *PromptStore) Pending(sessionID string, questions bool) []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, pr := range s.prompts {
		if pr.Question == questions && pr.SessionID == sessionID && !pr.cancelled {
			out = append(out, pr.Props)
		}
	}
	return out
}

// PendingAll returns every uncancelled pending prompt of the requested kind
// across all sessions.
func (s *PromptStore) PendingAll(questions bool) []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []map[string]any{}
	for _, pr := range s.prompts {
		if pr.Question == questions && !pr.cancelled {
			out = append(out, pr.Props)
		}
	}
	return out
}

func (s *PromptStore) Answer(id string, question bool, buildResponse func(*Prompt) any, eventType string, buildProps func(*Prompt) map[string]any) error {
	s.mu.Lock()
	pr := s.prompts[id]
	switch {
	case pr == nil || pr.Question != question || pr.cancelled:
		s.mu.Unlock()
		return platforms.ErrNotFound
	case pr.answering:
		s.mu.Unlock()
		return WithStatus(http.StatusConflict, errors.New("prompt is being answered"))
	}
	decision := PromptEvent(eventType, buildProps(pr))
	delivered := pr.reply != nil
	if delivered && (pr.reply.Type != decision.Type || !bytes.Equal(pr.reply.Properties, decision.Properties)) {
		s.mu.Unlock()
		name := s.PlatformName
		if name == "" {
			name = "provider"
		}
		return WithStatus(http.StatusUnprocessableEntity, fmt.Errorf("%s already received a different decision for this prompt; that decision stands", name))
	}
	pr.answering = true
	s.mu.Unlock()
	if !delivered {
		err := pr.Deliver(buildResponse(pr))
		s.mu.Lock()
		cancelled := pr.cancelled || (err != nil && pr.exited)
		switch {
		case cancelled:
			ev := PromptCancelEvent(pr.SessionID, id, pr.Question)
			pr.cancelled, pr.reply = true, &ev
		case err != nil:
			pr.answering = false
			s.mu.Unlock()
			return err
		default:
			pr.reply = &decision
		}
		s.mu.Unlock()
		if cancelled {
			if s.record(id, pr) != nil && s.RetryDelay != nil {
				s.recordLater(id, pr)
			}
			return platforms.ErrNotFound
		}
	}
	if err := s.record(id, pr); err != nil {
		if s.RetryDelay != nil {
			s.recordLater(id, pr)
		}
		return WithStatus(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", platforms.ErrReplyUnrecorded, err))
	}
	return nil
}

func (s *PromptStore) CancelPrompt(id string) error {
	s.mu.Lock()
	pr := s.prompts[id]
	var delivered *providerprotocol.Event
	if pr != nil {
		delivered = pr.reply
	}
	s.mu.Unlock()
	if pr == nil {
		return nil
	}
	event := PromptCancelEvent(pr.SessionID, id, pr.Question)
	if delivered != nil {
		event = *delivered
	}
	return s.supervisor().Publish(event, func() { s.Delete(id, pr) })
}

func (s *PromptStore) CancelMatching(exitOnly bool, pred func(*Prompt) bool) {
	s.mu.Lock()
	var ids []string
	for id, pr := range s.prompts {
		if pr.cancelled || pr.reply != nil || !pred(pr) {
			continue
		}
		if exitOnly && pr.answering {
			pr.exited = true
			continue
		}
		pr.cancelled = true
		if !pr.answering {
			ev := PromptCancelEvent(pr.SessionID, id, pr.Question)
			pr.reply, pr.answering = &ev, true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	prompts := make([]*Prompt, len(ids))
	for i, id := range ids {
		prompts[i] = s.prompts[id]
	}
	s.mu.Unlock()
	for i, id := range ids {
		if s.record(id, prompts[i]) != nil && s.RetryDelay != nil {
			s.recordLater(id, prompts[i])
		}
	}
}

func (s *PromptStore) record(id string, pr *Prompt) error {
	if s.OnHook != nil {
		s.OnHook("recording", pr.SessionID)
	}
	s.mu.Lock()
	event := *pr.reply
	s.mu.Unlock()
	err := s.supervisor().Publish(event, func() { s.Delete(id, pr) })
	s.mu.Lock()
	pr.answering = false
	s.mu.Unlock()
	if err == nil && s.OnRecorded != nil {
		s.OnRecorded(pr)
	}
	return err
}

func (s *PromptStore) recordLater(id string, pr *Prompt) {
	s.mu.Lock()
	running := pr.retrying
	pr.retrying = true
	s.mu.Unlock()
	if running {
		return
	}
	if s.OnRecorded != nil {
		s.OnRecorded(pr)
	}
	go func() {
		for delay := s.RetryDelay(); ; delay = min(2*delay, time.Minute) {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-s.Done:
				timer.Stop()
				s.mu.Lock()
				pr.retrying = false
				s.mu.Unlock()
				return
			}
			s.mu.Lock()
			gone, busy := s.prompts[id] != pr, pr.answering
			if !gone && !busy {
				pr.answering = true
			}
			s.mu.Unlock()
			if gone {
				return
			}
			if !busy && s.OnHook != nil {
				s.OnHook("record", id)
			}
			if !busy && s.record(id, pr) == nil {
				return
			}
		}
	}()
}
