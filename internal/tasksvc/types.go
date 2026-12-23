// Package tasksvc manages bounded, owner-local asynchronous Ocman work and
// durable progress records. It never persists closures or replays work on restart.
package tasksvc

import (
	"context"
	"errors"

	"github.com/ocman/ocman/internal/module"
)

var (
	ErrUnavailable = errors.New("background task manager unavailable")
	ErrClosed      = errors.New("background task manager is stopping")
	ErrBusy        = errors.New("background task already active")
	ErrNotFound    = errors.New("background task not found")
	ErrProgress    = errors.New("invalid background task progress")
)

type Status string

const (
	Queued      Status = "queued"
	Running     Status = "running"
	Succeeded   Status = "succeeded"
	Failed      Status = "failed"
	Cancelled   Status = "cancelled"
	Interrupted Status = "interrupted"
)

type Spec struct {
	Kind  string `json:"kind"`
	Key   string `json:"key,omitempty"` // optional active-task deduplication within Kind
	Title string `json:"title"`
	Scope string `json:"scope,omitempty"` // credential-free resource identity, not command input
}

// Progress counts completed units, including failed/skipped units. Total nil
// means unknown, not zero. Completion of a scan is separate from its success.
type Progress = module.Progress

type ScheduleInfo struct {
	IntervalMillis int64 `json:"intervalMillis"`
	NextRunAt      int64 `json:"nextRunAt,omitempty"`
	Runs           int64 `json:"runs"`
	// Trigger completes "Runs ..." for on-demand jobs without a fixed cadence.
	Trigger string `json:"trigger,omitempty"`
}

type Task struct {
	ID string `json:"id"`
	Spec
	OwnerID    string        `json:"ownerId"`
	Status     Status        `json:"status"`
	Progress   Progress      `json:"progress"`
	CreatedAt  int64         `json:"createdAt"`
	StartedAt  int64         `json:"startedAt,omitempty"`
	UpdatedAt  int64         `json:"updatedAt"`
	FinishedAt int64         `json:"finishedAt,omitempty"`
	Error      string        `json:"error,omitempty"`
	Schedule   *ScheduleInfo `json:"schedule,omitempty"`
}

type Work func(context.Context, *Reporter) error

// Reader exposes only task observations, never submission or cancellation.
type Reader interface {
	List(context.Context, Status, string, int) ([]Task, error)
	Get(context.Context, string) (Task, error)
	ActiveCount(context.Context) (int, error)
}

func ValidStatus(status Status) bool {
	switch status {
	case Queued, Running, Succeeded, Failed, Cancelled, Interrupted:
		return true
	}
	return false
}
