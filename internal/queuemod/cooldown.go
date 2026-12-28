package queuemod

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// quotaActionReasons are retry action reasons that mean the account is
// out of tokens, however soon the platform plans to retry.
var quotaActionReasons = map[string]bool{"account_rate_limit": true, "free_tier_limit": true}

// OnSessionRetry cools the session's provider when a retry parks longer
// than the patience threshold or names a quota wall. A short backoff is
// the platform's business. Like OnSessionIdle it runs on the module's
// lifetime with a bounded owner read, and Run joins it before state.db
// closes.
func (s *Module) OnSessionRetry(platformID, sessionID string, nextAttempt int64, actionReason string) {
	var wait time.Duration
	if nextAttempt > 0 {
		next := time.UnixMilli(nextAttempt)
		// ponytail: one entry per retrying session, dropped on its idle edge.
		s.retryNext.Store(fallKey(platformID, sessionID), next)
		wait = time.Until(next)
	}
	s.mu.Lock()
	if s.stopped || s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.idleHandlers.Add(1)
	lifetime := s.ctx
	s.mu.Unlock()
	defer s.idleHandlers.Done()

	ctx, cancel := context.WithTimeout(lifetime, ownerReadTimeout)
	defer cancel()
	if patience, _ := s.CooldownTimes(ctx); !quotaActionReasons[actionReason] && wait <= patience {
		return
	}
	if msg, ok := s.latestAssistant(ctx, platformID, sessionID); ok {
		s.recordCooldown(ctx, sessionID, msg.ProviderID, wait)
		s.abortParkedRetry(ctx, platformID, sessionID, msg.ProviderID)
	}
}

// recordQuotaCooldown cools the provider of a turn that ended in a 429
// and returns it ("" when the turn did not die on a quota wall), with the ID
// of the message that ended the turn.
// Auth failures and context overflow are deliberately ignored: another
// model fixes neither, and switching would hide the misconfiguration.
func (s *Module) recordQuotaCooldown(ctx context.Context, platformID, sessionID string) (provider, messageID string) {
	next, _ := s.retryNext.LoadAndDelete(fallKey(platformID, sessionID))
	msg, ok := s.latestAssistant(ctx, platformID, sessionID)
	if !ok || !msg.quotaFailed() {
		return "", msg.id
	}
	d := quotaResetIn(msg.Error.Data.ResponseHeaders, time.Now())
	if t, ok := next.(time.Time); ok && d <= 0 {
		d = time.Until(t)
	}
	s.recordCooldown(ctx, sessionID, msg.ProviderID, d)
	return msg.ProviderID, msg.id
}

func (s *Module) recordCooldown(ctx context.Context, sessionID, provider string, d time.Duration) {
	if svc := s.d.Sessions(); svc != nil && provider != "" {
		if scoped, ok := svc.(interface {
			RecordSessionCooldown(context.Context, string, string, time.Duration)
		}); ok {
			scoped.RecordSessionCooldown(ctx, sessionID, provider, d)
		} else {
			svc.RecordCooldown(ctx, provider, d)
		}
	}
}

// assistantMessage is the slice of an OpenCode assistant message that
// quota detection reads.
type assistantMessage struct {
	id         string
	Role       string `json:"role"`
	ProviderID string `json:"providerID"`
	Error      *struct {
		Name string `json:"name"`
		Data struct {
			StatusCode      int               `json:"statusCode"`
			ResponseHeaders map[string]string `json:"responseHeaders"`
		} `json:"data"`
	} `json:"error"`
}

func (m assistantMessage) quotaFailed() bool {
	return m.Error != nil && m.Error.Name == "APIError" && m.Error.Data.StatusCode == http.StatusTooManyRequests
}

// latestAssistant returns the session's newest message when it is an
// assistant message.
func (s *Module) latestAssistant(ctx context.Context, platformID, sessionID string) (assistantMessage, bool) {
	var msg assistantMessage
	p, ok := s.d.Adapter(ctx, platformID, sessionID)
	if !ok {
		return msg, false
	}
	detail, err := p.Session(ctx, sessionID, 1, 0)
	if err != nil || detail == nil || len(detail.Messages) == 0 ||
		json.Unmarshal(detail.Messages[0].Data, &msg) != nil || msg.Role != "assistant" {
		return assistantMessage{}, false
	}
	msg.id = detail.Messages[0].ID
	return msg, true
}

// quotaResetIn reads how long until the provider accepts requests again
// from persisted response headers; <= 0 when none is known.
func quotaResetIn(headers map[string]string, now time.Time) time.Duration {
	h := make(map[string]string, len(headers))
	for k, v := range headers {
		h[strings.ToLower(k)] = strings.TrimSpace(v)
	}
	if ms, err := strconv.ParseFloat(h["retry-after-ms"], 64); err == nil {
		return time.Duration(ms * float64(time.Millisecond))
	}
	if v := h["retry-after"]; v != "" {
		if sec, err := strconv.ParseFloat(v, 64); err == nil {
			return time.Duration(sec * float64(time.Second))
		}
		if t, err := http.ParseTime(v); err == nil {
			return t.Sub(now)
		}
	}
	// ponytail: the latest of the anthropic-ratelimit-*-reset headers,
	// not the one whose remaining hit zero; the patience floor absorbs
	// the difference.
	var latest time.Time
	for k, v := range h {
		if strings.HasPrefix(k, "anthropic-ratelimit-") && strings.HasSuffix(k, "-reset") {
			if t, err := time.Parse(time.RFC3339, v); err == nil && t.After(latest) {
				latest = t
			}
		}
	}
	if latest.IsZero() {
		return 0
	}
	return latest.Sub(now)
}
