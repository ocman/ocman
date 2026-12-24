package platforms

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
)

// ErrHelperToolAccess reports a helper that could have used, or did use, a
// tool. Its answer is discarded.
var ErrHelperToolAccess = errors.New("the helper was not tool-free, so its answer was discarded")

// ErrHelperNotCleaned reports a helper whose native session could not be
// removed. It may come with a complete answer, which is still good; keep the
// helper's ID and call CleanToolFreeHelper again later.
var ErrHelperNotCleaned = errors.New("the helper session could not be removed")

// ToolFreeHelperRequest asks one question outside any user conversation.
type ToolFreeHelperRequest struct {
	// ID comes from NewHelperID. Record it before the call, so a helper that
	// outlives this process can still be cleaned up.
	ID        string
	SessionID string // conversation that asked; usage is attributed to it
	Directory string
	Model     string // as SessionDetail.DefaultModel; empty uses the platform default
	System    string // trusted instructions
	Prompt    string // the question and quoted data
}

// HelperUsage is what one helper run cost, in the units history ingestion uses.
type HelperUsage struct {
	Provider         string
	Model            string
	Cost             float64
	TokensInput      int64
	TokensOutput     int64
	TokensReasoning  int64
	TokensCacheRead  int64
	TokensCacheWrite int64
}

// ToolFreeHelperResult is a finished helper run. A failed run may still carry
// Usage, because its tokens were spent.
type ToolFreeHelperResult struct {
	Text  string
	Usage []HelperUsage // one entry per model used
}

// ToolFreeHelper runs a temporary native session that cannot use tools. An
// adapter implements it only when the platform enforces that, including for
// tools it would otherwise allow without asking; a prompt asking for restraint
// is not enough. The run must not reach the user's sessions, their events,
// listings or history, and must leave no native session behind.
//
// Implemented on the owning machine; remote proxies leave helpers to the owner.
type ToolFreeHelper interface {
	RunToolFreeHelper(context.Context, ToolFreeHelperRequest) (*ToolFreeHelperResult, error)
	// CleanToolFreeHelper removes what a run with this ID left behind. It is
	// idempotent: a helper that is already gone is not an error.
	CleanToolFreeHelper(ctx context.Context, id string) error
}

const helperIDPrefix = "helper_"

// NewHelperID mints the identity of one helper run.
func NewHelperID() string {
	return helperIDPrefix + strings.ReplaceAll(uuid.NewString(), "-", "")
}

// HelperIDSuffix returns the random part of a helper ID, for adapters that
// derive a native ID from it. ok is false for anything NewHelperID did not make.
func HelperIDSuffix(id string) (suffix string, ok bool) {
	suffix, ok = strings.CutPrefix(id, helperIDPrefix)
	if !ok || len(suffix) != 32 {
		return "", false
	}
	if _, err := uuid.Parse(suffix); err != nil {
		return "", false
	}
	return suffix, true
}
