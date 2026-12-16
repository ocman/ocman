package platforms

import "context"

// HandoffCapabilities describes the execution path, including the transport
// in use. A composer alone doesn't imply support for switching sessions.
type HandoffCapabilities struct {
	NativeCancelReceipt bool `json:"nativeCancelReceipt,omitempty"`
	Supported           bool `json:"supported"`
	DeltaHistory        bool `json:"deltaHistory"`
	QueueSwitch         bool `json:"queueSwitch"`
	InterruptRestart    bool `json:"interruptRestart"`
	MaxHistoryBytes     int  `json:"maxHistoryBytes"`
}

func TextHandoff(restart bool, budget int) HandoffCapabilities {
	return HandoffCapabilities{Supported: true, DeltaHistory: true, QueueSwitch: true, InterruptRestart: restart, MaxHistoryBytes: budget}
}

// NativeWork is work a platform runs on its own for a session, outside Ocman's
// view of turns, prompts and background tasks: schedules, timers, wake-ups or
// loops. A platform switch stops it and describes it in the transfer brief so
// the destination can recreate what is still needed.
type NativeWork struct {
	// ID is opaque to Ocman and passed back to StopNativeWork.
	ID string `json:"id"`
	// Kind is a short noun such as "schedule", "timer" or "loop".
	Kind string `json:"kind"`
	// Description says what the work does, in terms the destination model can
	// act on, such as the prompt or command it runs.
	Description string `json:"description"`
	// When is a human-readable cadence or next due time, if any.
	When string `json:"when,omitempty"`
}

// NativeWorkController lists and stops platform-owned work for one session.
// Every platform that can run such work must implement it: a switch treats an
// adapter without it as having none. Errors are returned, never partial lists,
// because the switch fails closed when it cannot account for running work.
type NativeWorkController interface {
	NativeWork(ctx context.Context, sessionID string) ([]NativeWork, error)
	// StopNativeWork stops the listed work. It returns nil only when every
	// item no longer runs; work that already ended is not an error.
	StopNativeWork(ctx context.Context, sessionID string, ids []string) error
}

// SwitchItem is one entry of the inventory shown before a switch.
type SwitchItem struct {
	// Kind is "turn", "permission", "question", "task", "service",
	// "subagent", "queued", "rules" or a NativeWork kind.
	Kind string `json:"kind"`
	// Action is "stop" for work the switch ends, or "move" for state Ocman
	// carries to the destination itself.
	Action      string `json:"action"`
	Description string `json:"description"`
}

// SwitchConfirmation is the 409 body returned when a send that switches
// platforms would stop or move work. Resending with Token confirms exactly
// these items; a different inventory yields a new token.
type SwitchConfirmation struct {
	Code  string       `json:"code"` // always SwitchConfirmCode
	Token string       `json:"token"`
	Items []SwitchItem `json:"items"`
}

const SwitchConfirmCode = "switch-confirm"
