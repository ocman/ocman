package protocol

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ActivitySessionCapability adds best-effort reports of the tools an owned
// session uses, for requests that opted into previews with Stream.
var ActivitySessionCapability = Capability{Name: "session", Version: Version{Major: 1, Minor: 13}}

const SessionActivityMethod = "activity"

// SessionMaxActivityTitleBytes bounds SessionActivity.Title.
const SessionMaxActivityTitleBytes = 200

// States of a SessionActivity.
const (
	SessionActivityRunning = "running"
	SessionActivityDone    = "done"
	SessionActivityFailed  = "failed"
)

// SessionActivity is one tool call. It replaces the previous report with the
// same session and activity ID. It never holds arguments or output.
type SessionActivity struct {
	SessionID  string `json:"sessionId"`
	TurnID     string `json:"turnId"` // the assistant message that made the call
	ActivityID string `json:"activityId"`
	Tool       string `json:"tool"` // as the platform names it
	// Title is what the agent wrote about the call: one line, or empty.
	Title string `json:"title,omitempty"`
	// State is "running", "done" or "failed".
	State string `json:"state"`
	// StartedAt and EndedAt are zero when the platform does not report them.
	StartedAt int64 `json:"startedAtUnixMs,omitempty"`
	EndedAt   int64 `json:"endedAtUnixMs,omitempty"`
}

func (a SessionActivity) Validate() error {
	if !validText(a.SessionID) || !validText(a.TurnID) || !validText(a.ActivityID) || !validText(a.Tool) ||
		a.Title != SessionActivityTitle(a.Title) || a.StartedAt < 0 || a.EndedAt < 0 {
		return ErrInvalidMessage
	}
	switch a.State {
	case SessionActivityRunning, SessionActivityDone, SessionActivityFailed:
		return nil
	}
	return ErrInvalidMessage
}

// SessionActivityTitle turns a description into the single bounded line that
// SessionActivity.Title accepts.
func SessionActivityTitle(text string) string { return displayLine(text, SessionMaxActivityTitleBytes) }

// displayLine joins text into one line of at most limit bytes.
func displayLine(text string, limit int) string {
	text = strings.ToValidUTF8(text, "")
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if len(text) <= limit {
		return text
	}
	end := limit
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return strings.TrimSpace(text[:end])
}

// SessionActivityAllowed applies all existing session grants, plus the opt-in.
func SessionActivityAllowed(d Description, grants []string) error {
	if err := SessionAllowed(d, grants); err != nil {
		return err
	}
	if sessionVersion(d).Minor < ActivitySessionCapability.Version.Minor {
		return &WireError{Category: ErrorNotFound}
	}
	return nil
}

// Activity attempts a report once. The host must prove session ownership
// before calling this broker, just as it does for Partial.
func (b *SessionBroker) Activity(ctx context.Context, pluginID, operationID string, activity SessionActivity) error {
	if activity.Validate() != nil || !validText(operationID) {
		return &WireError{Category: ErrorInvalidArgument}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	value, err := unaryCall(ctx, b.authorize, b.call, pluginID, SessionActivityAllowed, activity, func(d Description) Call {
		return Call{OperationID: operationID, Capability: SessionCapability.Name, Version: sessionVersion(d), Method: SessionActivityMethod}
	})
	return sessionAck(value, err)
}
