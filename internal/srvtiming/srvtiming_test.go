package srvtiming

import (
	"context"
	"strings"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestCollector_HeaderWithDescription(t *testing.T) {
	c := NewCollector()
	c.add("db", 12*time.Millisecond, "GET /foo")
	got := c.Header()
	if got != `db;dur=12.0;desc="GET /foo"` {
		t.Errorf("got %q", got)
	}
}

func TestCollector_HeaderEscapesQuotes(t *testing.T) {
	c := NewCollector()
	c.add("db", time.Millisecond, `with "quotes" and \backslash`)
	got := c.Header()
	want := `db;dur=1.0;desc="with \"quotes\" and \\backslash"`
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestCollector_HeaderSkipsOversizedEntries(t *testing.T) {
	c := NewCollector()
	c.add("long", time.Millisecond, strings.Repeat("a", 9<<10))
	c.add("escaped", time.Millisecond, strings.Repeat(`"`, 5<<10))
	c.add("db", time.Millisecond, "ok")
	if got, want := c.Header(), `db;dur=1.0;desc="ok"`; got != want {
		t.Fatalf("got a %d-byte header, want only %q", len(got), want)
	}
}

func TestSanitiseName_DropsInvalidCharacters(t *testing.T) {
	cases := map[string]string{
		"":              "anon",
		"plain":         "plain",
		"db_query":      "db_query",
		"db query":      "db_query",
		"http;get":      "http_get",
		"a/b":           "a_b",
		"unicode-café":  "unicode-caf__",
		"!#$%&'*+-.^|~": "!#$%&'*+-.^|~",
	}
	for in, want := range cases {
		if got := sanitiseName(in); got != want {
			t.Errorf("sanitiseName(%q) = %q, want %q", in, got, want)
		}
	}
}

// withRecordingTracer returns a context carrying a recording span
// produced by an in-memory tracer provider. The returned exporter
// can be queried after End() to assert what spans were emitted.
func withRecordingTracer(t *testing.T) (context.Context, *tracetest.InMemoryExporter, trace.Span) {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	ctx, parent := tp.Tracer("test").Start(context.Background(), "parent")
	return ctx, exp, parent
}

func TestBegin_ZeroPhaseEndIsNoop(t *testing.T) {
	var p Phase
	p.End() // must not panic
	p.EndWithDesc("ignored")
	// A zero Phase must stay inert: nothing recorded anywhere.
	c := NewCollector()
	if got := c.Header(); got != "" {
		t.Fatalf("zero Phase leaked into a collector: %q", got)
	}
}

func TestPhase_EndWithDescPropagatesToCollectorAndSpan(t *testing.T) {
	ctx, exp, parent := withRecordingTracer(t)
	c := NewCollector()
	ctx = WithCollector(ctx, c)

	p := Begin(ctx, "step")
	p.EndWithDesc("important detail")
	parent.End()

	if !strings.Contains(c.Header(), `desc="important detail"`) {
		t.Errorf("collector header missing desc: %q", c.Header())
	}
	for _, s := range exp.GetSpans() {
		if s.Name == "phase:step" {
			if !hasAttr(s, "ocman.phase.description", "important detail") {
				t.Errorf("span missing description attribute; got %+v", s.Attributes)
			}
			return
		}
	}
	t.Fatalf("phase span not found")
}

func hasAttr(s tracetest.SpanStub, key, value string) bool {
	for _, a := range s.Attributes {
		if string(a.Key) == key && a.Value.AsString() == value {
			return true
		}
	}
	return false
}
