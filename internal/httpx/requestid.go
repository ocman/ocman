package httpx

import (
	"context"
	"crypto/rand"
	"regexp"
	"strings"

	log "github.com/sirupsen/logrus"
	"go.opentelemetry.io/otel/trace"
)

// RequestIDHeader names the response header that carries the request's ID.
const RequestIDHeader = "X-Ocman-Request-Id"

const requestIDLength = 12

var requestIDPattern = regexp.MustCompile(`^[a-z0-9]{12}$`)

type requestIDKey struct{}

// NewRequestID returns a random ID that ties one request to its log lines. It
// is short enough to read aloud and is never a credential.
func NewRequestID() string { return strings.ToLower(rand.Text()[:requestIDLength]) }

// WithRequestID attaches id to ctx. An ID that NewRequestID could not have made
// is ignored, because a caller may have received it from another machine.
func WithRequestID(ctx context.Context, id string) context.Context {
	if !requestIDPattern.MatchString(id) {
		return ctx
	}
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestID returns the ID attached to ctx, or "".
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// LogContextHook adds request_id and trace_id to every entry whose context has
// them. Install it before hooks that write entries, because they only see
// fields added by earlier hooks.
type LogContextHook struct{}

func (LogContextHook) Levels() []log.Level { return log.AllLevels }

func (LogContextHook) Fire(entry *log.Entry) error {
	if entry.Context == nil {
		return nil
	}
	if id := RequestID(entry.Context); id != "" {
		entry.Data["request_id"] = id
	}
	if span := trace.SpanContextFromContext(entry.Context); span.HasTraceID() {
		entry.Data["trace_id"] = span.TraceID().String()
	}
	return nil
}
