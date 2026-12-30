package httpx

import (
	"context"
	"io"
	"net/http/httptest"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"go.opentelemetry.io/otel/trace"
)

func TestRequestIDOnlyAcceptsItsOwnFormat(t *testing.T) {
	id := NewRequestID()
	if got := RequestID(WithRequestID(t.Context(), id)); got != id || id == NewRequestID() {
		t.Fatalf("id = %q, got %q", id, got)
	}
	for _, bad := range []string{"", "short", "ABC123DEF456", "abc123def456 level=error"} {
		if got := RequestID(WithRequestID(t.Context(), bad)); got != "" {
			t.Errorf("WithRequestID(%q) kept %q", bad, got)
		}
	}
}

func TestLogContextHookNamesRequestAndTrace(t *testing.T) {
	logger := log.New()
	logger.SetOutput(io.Discard)
	logger.AddHook(LogContextHook{})
	hook := logtest.NewLocal(logger)

	ctx := WithRequestID(t.Context(), "abc123def456")
	logger.WithContext(ctx).Info("no trace")
	if e := hook.LastEntry(); e.Data["request_id"] != "abc123def456" || e.Data["trace_id"] != nil {
		t.Fatalf("fields = %v", e.Data)
	}
	span := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}})
	logger.WithContext(trace.ContextWithSpanContext(ctx, span)).Info("traced")
	if e := hook.LastEntry(); e.Data["trace_id"] != span.TraceID().String() {
		t.Fatalf("fields = %v", e.Data)
	}
	logger.WithContext(context.Background()).Info("outside a request")
	logger.Info("no context")
	if e := hook.LastEntry(); len(e.Data) != 0 {
		t.Fatalf("fields = %v", e.Data)
	}
}

func TestLogEntryCarriesTheRequestContext(t *testing.T) {
	w := WithRequestLog(WithRequestID(t.Context(), "first0000000"), httptest.NewRecorder())
	if got := RequestID(LogEntry(w).Context); got != "first0000000" {
		t.Fatalf("request ID = %q", got)
	}
	ctx := WithRequestID(t.Context(), "abc123def456")
	SetLogContext(w, ctx)
	if got := RequestID(LogEntry(w).Context); got != "abc123def456" {
		t.Fatalf("request ID = %q", got)
	}
	SetLogContext(httptest.NewRecorder(), ctx) // no log to change
	var none *RequestLog
	if none.Entry().Context != nil {
		t.Fatal("nil log has a context")
	}
}
