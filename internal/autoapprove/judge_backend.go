package autoapprove

import (
	"context"
	"fmt"
	"runtime/debug"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/platforms"
)

// Judge evaluates a permission without owning the approval or cache policy.
// A backend may report an in-flight judge session through onSessionCreated.
type Judge interface {
	JudgeWithCallback(ctx context.Context, directory, permission string, patterns []string, metadata map[string]any, customSections []PromptSection, onSessionCreated func(string)) JudgeResult
}

const verdictNeedsUser judgeVerdict = "needs-user"

// judgePermission selects a backend for each permission, after the cache gates.
func (s *Service) judgePermission(ctx context.Context, platformID platforms.ID, directory, permission string, patterns []string, metadata map[string]any, sections []PromptSection, onSessionCreated func(string)) (result JudgeResult) {
	start := time.Now()
	backendName := "unavailable"
	defer func() { recordJudgeMetrics(ctx, backendName, time.Since(start), result) }()
	var backend Judge
	config, err := LoadJudgeEndpoint(ctx, s.deps.Store)
	if err != nil {
		return endpointFailure("Could not read reviewer endpoint settings.")
	}
	if config.Format != "" {
		backend = s.judge
	} else if s.deps.SelectJudge != nil {
		backend = s.deps.SelectJudge(platformID, directory)
	} else if s.namedReviewerConfigured(ctx) {
		backend = s.judge // an unavailable explicit account must fail, not fall back
	} else if s.judge != nil && s.judge.openCodePort != nil && s.judge.openCodePort(directory) != "" {
		backend = s.judge
	} else if s.deps.FallbackJudge != nil {
		backend = s.deps.FallbackJudge
	}
	if backend == nil {
		return JudgeResult{Verdict: verdictNeedsUser, Reasoning: "No auto-approve judge backend is available; please review this permission."}
	}
	switch backend.(type) {
	case *PermissionJudge:
		backendName = "opencode"
	case ClaudeJudge, *ClaudeJudge:
		backendName = "claudecode"
	default:
		backendName = "custom"
	}
	if config.Format != "" {
		backendName = config.Format
	}
	return evaluateJudge(ctx, func() JudgeResult {
		return backend.JudgeWithCallback(ctx, directory, permission, patterns, metadata, sections, onSessionCreated)
	})
}

// evaluateJudge runs one backend call. A backend that panics (a malformed
// reply tripping a parser, say) made no safety assessment, so its result is
// the failed evaluation an unreachable backend reports: the caller completes
// the lifecycle and hands the prompt to the user, instead of the job dying
// with the browser still "checking" and no needs-user report.
func evaluateJudge(ctx context.Context, call func() JudgeResult) (result JudgeResult) {
	defer func() {
		if r := recover(); r != nil {
			// Never the value: it can hold the judged command.
			judgeLog(ctx).WithFields(log.Fields{"type": fmt.Sprintf("%T", r), "stack": string(debug.Stack())}).Error("auto-approve judge panicked")
			result = JudgeResult{Verdict: verdictUnsafe, EvaluationFailed: true, Reasoning: "The auto-approve judge failed; please review this permission."}
		}
	}()
	return call()
}
