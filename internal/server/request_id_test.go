package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/ocman/ocman/internal/httpx"
)

var errTest = errors.New("disk on fire")

// The reference a user sees must find the handler's log line, the request line
// and the trace.
func TestRequestIDTiesResponseLogsAndTraceTogether(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })
	log.AddHook(httpx.LogContextHook{})
	hook := logtest.NewGlobal()
	defer log.StandardLogger().ReplaceHooks(make(log.LevelHooks))

	api := http.NewServeMux()
	api.HandleFunc("GET /api/fail", func(w http.ResponseWriter, _ *http.Request) {
		httpx.ServerError(w, "reading the thing", errTest)
	})
	h := withRequestID(withRequestTiming(withPanicLog(withOTel(withLogRoute(api, api)))))
	req := httptest.NewRequest(http.MethodGet, "/api/fail", nil)
	req.Header.Set(httpx.RequestIDHeader, "forged000000")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	id := rr.Header().Get(httpx.RequestIDHeader)
	if id == "" || id == "forged000000" {
		t.Fatalf("request ID = %q", id)
	}
	ended := spans.Ended()
	if len(ended) != 1 {
		t.Fatalf("spans = %d", len(ended))
	}
	want := log.Fields{"request_id": id, "trace_id": ended[0].SpanContext().TraceID().String()}
	assertLogged(t, hook, "reading the thing", want)
	assertLogged(t, hook, "request failed", want)
	found := false
	for _, attr := range ended[0].Attributes() {
		found = found || string(attr.Key) == "ocman.request_id" && attr.Value.AsString() == id
	}
	if !found {
		t.Fatalf("span attributes = %v", ended[0].Attributes())
	}
}

func TestDiagnosticsRouteReportsThisServer(t *testing.T) {
	srv := testServer(t).WithVersion("v1.2.3-test").WithLogPath(filepath.Join(t.TempDir(), "none.log"))
	srv.auth = newTestAuth(t, "hunter2")
	req := httptest.NewRequest(http.MethodGet, "/api/diagnostics", nil)
	rr := httptest.NewRecorder()
	serveRoutes(t, srv, rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous request got %d", rr.Code)
	}
	srv.auth = nil
	rr = httptest.NewRecorder()
	serveRoutes(t, srv, rr, req)
	for _, want := range []string{"version: v1.2.3-test", "MCP listener", "opencode (opencode)"} {
		if !strings.Contains(rr.Body.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, rr.Body.String())
		}
	}
}
