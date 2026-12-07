package server

import (
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
)

// --- parseRateLimitNotice tests ---

func TestParseRateLimitNotice_WithRetrySuffix(t *testing.T) {
	msg := "this request would exceed your account's rate limit. Please try again later [retrying in 5m attempt 1]"
	at := int64(1700000000000)
	got, ok := parseRateLimitNotice(msg, at)
	if !ok {
		t.Fatal("expected match")
	}
	wantRetryAt := at + 5*60*1000
	if got.RetryAt != wantRetryAt {
		t.Errorf("retryAt = %d, want %d", got.RetryAt, wantRetryAt)
	}
	if got.Attempt != 1 {
		t.Errorf("attempt = %d, want 1", got.Attempt)
	}
}

func TestParseRateLimitNotice_RetryWithHashAttempt(t *testing.T) {
	msg := "This request would exceed your account's rate limit. Please try again later. [retrying in 1h attempt #1]"
	at := int64(1700000000000)
	got, ok := parseRateLimitNotice(msg, at)
	if !ok {
		t.Fatal("expected match")
	}
	if got.Message != "This request would exceed your account's rate limit. Please try again later." {
		t.Errorf("message = %q, want retry suffix stripped", got.Message)
	}
	if got.RetryAt != at+60*60*1000 {
		t.Errorf("retryAt = %d, want %d", got.RetryAt, at+60*60*1000)
	}
	if got.Attempt != 1 {
		t.Errorf("attempt = %d, want 1", got.Attempt)
	}
}

func TestParseRateLimitNotice_CaseInsensitive(t *testing.T) {
	msg := "This Request Would Exceed Your Account's Rate Limit."
	_, ok := parseRateLimitNotice(msg, 0)
	if !ok {
		t.Fatal("expected case-insensitive match")
	}
}

func TestParseRateLimitNotice_UnrelatedError(t *testing.T) {
	tests := []string{
		"connection refused",
		"model not found",
		"",
		"ProviderModelNotFoundError",
	}
	for _, msg := range tests {
		if _, ok := parseRateLimitNotice(msg, 0); ok {
			t.Errorf("should not match %q", msg)
		}
	}
}

func TestParseRateLimitNotice_MalformedBracketSuffix(t *testing.T) {
	msg := "rate limit exceeded [retrying in garbage attempt abc]"
	got, ok := parseRateLimitNotice(msg, 1700000000000)
	if !ok {
		t.Fatal("expected match on the rate-limit phrase even with malformed suffix")
	}
	// Malformed duration → retryAt stays 0
	if got.RetryAt != 0 {
		t.Errorf("expected retryAt=0 for malformed duration, got %d", got.RetryAt)
	}
}

func TestParseProviderOverloadNotice(t *testing.T) {
	tests := []string{
		"provider is overloaded, please try again later",
		"model is currently at capacity [retrying in 30s attempt 2]",
		"ProviderOverloadedError",
	}
	for _, msg := range tests {
		if _, ok := parseProviderOverloadNotice(msg, 1700000000000); !ok {
			t.Errorf("expected provider overload match for %q", msg)
		}
	}
}

func TestParseProviderOverloadNotice_UnrelatedError(t *testing.T) {
	tests := []string{
		"connection refused",
		"model not found",
		"invalid api key",
		"temporarily unavailable API key",
	}
	for _, msg := range tests {
		if _, ok := parseProviderOverloadNotice(msg, 0); ok {
			t.Errorf("should not match %q", msg)
		}
	}
}

// --- deriveSessionNotice tests ---

func TestDeriveSessionNotice_PreservesLiveRetry(t *testing.T) {
	notice := &db.SessionNotice{Kind: "rate_limit", Message: "rate limited", RetryAt: 42, Attempt: 2}
	for _, platform := range []string{"opencode", "r-owner:opencode"} {
		s := db.Session{Platform: platform, Status: db.StatusBusy, Notice: notice}
		rows := []db.Session{s}
		applySessionNotice(rows)
		if rows[0].Notice != notice {
			t.Fatalf("%s list notice overwritten: %+v", platform, rows[0].Notice)
		}
		if got := deriveSessionNotice(s); got != notice {
			t.Fatalf("%s live notice overwritten: %+v", platform, got)
		}
	}
}

func TestDeriveSessionNotice_BusyAfterRetryDeadline(t *testing.T) {
	s := db.Session{
		Status:           db.StatusBusy,
		LastErrorMessage: "rate limit exceeded [retrying in 5m attempt 1]",
		LastErrorAt:      time.Now().Add(-10 * time.Minute).UnixMilli(),
	}
	if notice := deriveSessionNotice(s); notice != nil {
		t.Fatalf("expired retry should not produce a notice, got %+v", notice)
	}
}

func TestDeriveSessionNotice_NonErrorStatus(t *testing.T) {
	for _, status := range []db.SessionStatus{db.StatusDone, db.StatusWaiting, db.StatusInterrupted} {
		s := db.Session{
			Status:           status,
			LastErrorMessage: "rate limit exceeded",
		}
		if notice := deriveSessionNotice(s); notice != nil {
			t.Errorf("status=%q should not produce a notice, got %+v", status, notice)
		}
	}
}

func TestDeriveSessionNotice_AbortedMessage(t *testing.T) {
	for name, message := range map[string]string{
		"MessageAbortedError": "The message was aborted",
		"AbortError":          "The message was aborted",
		"aborted":             "Step interrupted",
	} {
		s := db.Session{
			Status:           db.StatusError,
			LastErrorName:    name,
			LastErrorMessage: message,
		}
		if notice := deriveSessionNotice(s); notice != nil {
			t.Errorf("%s should appear in the conversation, not a toast: %+v", name, notice)
		}
	}
}

// --- applySessionNotice tests ---
