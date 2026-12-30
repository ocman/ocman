package httpx

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"sync"

	log "github.com/sirupsen/logrus"
)

// RequestLog collects the fields that identify what a request is about, such as
// its session, platform and directory. A nil RequestLog records nothing.
type RequestLog struct {
	mu     sync.Mutex
	ctx    context.Context // request ID and trace for LogContextHook
	fields log.Fields
	direct bool // no middleware logs this request's failure
}

// NewRequestLog starts a log for the request served under ctx.
func NewRequestLog(ctx context.Context) *RequestLog { return &RequestLog{ctx: ctx} }

// Entry starts a log line with the recorded fields and the request's context.
func (l *RequestLog) Entry() *log.Entry {
	entry := log.WithFields(l.Fields())
	if l == nil {
		return entry
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ctx == nil {
		return entry
	}
	return entry.WithContext(l.ctx)
}

// SetLogContext replaces the context of the request's later log lines, such as
// after a trace has started.
func SetLogContext(w http.ResponseWriter, ctx context.Context) {
	if l := requestLogOf(w); l != nil {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.ctx = ctx
	}
}

// Fields returns a copy of what was recorded so far.
func (l *RequestLog) Fields() log.Fields {
	if l == nil {
		return log.Fields{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(log.Fields, len(l.fields))
	maps.Copy(out, l.fields)
	return out
}

func (l *RequestLog) add(fields log.Fields) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fields == nil {
		l.fields = make(log.Fields, len(fields))
	}
	for key, value := range fields {
		if value != "" && value != nil {
			l.fields[key] = value
		}
	}
}

// RequestLogger is a ResponseWriter that carries its request's log fields. It
// returns nil to defer to the writer it wraps.
type RequestLogger interface{ RequestLog() *RequestLog }

type requestLogWriter struct {
	http.ResponseWriter
	log RequestLog
}

func (w *requestLogWriter) RequestLog() *RequestLog     { return &w.log }
func (w *requestLogWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// WithRequestLog gives log fields to a request that bypasses the server's
// middleware, such as an MCP tool or remote owner calling a handler directly.
// ctx carries the caller's request ID and trace into the log lines.
func WithRequestLog(ctx context.Context, w http.ResponseWriter) http.ResponseWriter {
	return &requestLogWriter{ResponseWriter: w, log: RequestLog{ctx: ctx, direct: true}}
}

func requestLogOf(w http.ResponseWriter) *RequestLog {
	for w != nil {
		if carrier, ok := w.(RequestLogger); ok {
			if l := carrier.RequestLog(); l != nil {
				return l
			}
		}
		wrapped, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		w = wrapped.Unwrap()
	}
	return nil
}

// AddLogFields names what the request is about in every later diagnostic for
// it, including the middleware's own failure line. Empty values are skipped.
// Never add request bodies, prompts, credentials or query strings.
func AddLogFields(w http.ResponseWriter, fields log.Fields) { requestLogOf(w).add(fields) }

// LogEntry starts a log line carrying the request's fields.
func LogEntry(w http.ResponseWriter) *log.Entry {
	return requestLogOf(w).Entry()
}

// Fail logs err with the request's fields and answers with a message that is
// safe to show. Use ServerError when a generic 500 is enough.
func Fail(w http.ResponseWriter, operation string, err error, message string, code int) {
	if WriteCancellation(w, operation, err) {
		return
	}
	LogEntry(w).WithError(err).Warn(operation)
	http.Error(w, message, code)
}

// Unavailable answers 503 for an expected condition such as a disconnected
// machine. The cause appears on the request's failure line. A handler called
// without the middleware has no such line, so the cause is logged here.
func Unavailable(w http.ResponseWriter, err error, message string) {
	if l := requestLogOf(w); l != nil && !l.direct {
		l.add(log.Fields{log.ErrorKey: err})
	} else if !errors.Is(err, context.Canceled) {
		LogEntry(w).WithError(err).Warn("request unavailable")
	}
	http.Error(w, message, http.StatusServiceUnavailable)
}

// URLOrigin reduces a configured URL to its scheme and host for logs, because
// the rest can hold credentials.
func URLOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "invalid"
	}
	return u.Scheme + "://" + u.Host
}
