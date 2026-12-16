// Package sessionfailure defines a provider-neutral execution failure that did
// not need an assistant message to be reported.
package sessionfailure

import (
	"encoding/json"
	"regexp"
	"strings"
)

type Failure struct {
	EventID    string `json:"eventID"`
	SessionID  string `json:"sessionID"`
	OccurredAt int64  `json:"occurredAt"`
	Name       string `json:"name"`
	Message    string `json:"message"`
	StatusCode int    `json:"statusCode,omitempty"`
}

var secret = regexp.MustCompile(`(?i)(?:\b(?:bearer|basic)\s+[^\s,;]+|\b(?:api[_ -]?key|access[_ -]?token|refresh[_ -]?token|password|authorization)["']?\s*[:=]\s*["']?(?:(?:bearer|basic)\s+)?[^\s,;]+|\b(?:sk-|gh[pousr]_)[\w-]{10,})`)

// Parse keeps a bounded diagnostic line, never response bodies or stacks.
func Parse(raw []byte) (Failure, bool) {
	var p struct {
		Failure
		Transient bool `json:"transient"`
		Error     struct {
			Name    string `json:"name"`
			Message string `json:"message"`
			Data    struct {
				Message    string `json:"message"`
				StatusCode int    `json:"statusCode"`
			} `json:"data"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &p) != nil || p.SessionID == "" || p.Transient {
		return Failure{}, false
	}
	f := p.Failure
	f.Name = clean(p.Error.Name)
	if f.Name == "MessageAbortedError" {
		return Failure{}, false
	}
	f.Message = clean(p.Error.Data.Message)
	if f.Message == "" {
		f.Message = clean(p.Error.Message)
	}
	if f.Message == "" && f.Name != "" {
		f.Message = "The agent could not complete the turn."
	}
	f.StatusCode = p.Error.Data.StatusCode
	return f, f.Message != ""
}

func clean(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	s, _, _ = strings.Cut(s, "\r")
	s = secret.ReplaceAllString(s, "[redacted]")
	if rs := []rune(s); len(rs) > 500 {
		s = string(rs[:500]) + "…"
	}
	return s
}
