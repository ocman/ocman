package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/remote"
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

func TestRejectedHostGetsARequestID(t *testing.T) {
	previous := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(previous) })
	log.AddHook(httpx.LogContextHook{})
	hook := logtest.NewGlobal()
	req := httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	req.Host = "evil.example"
	rr := httptest.NewRecorder()
	testServer(t).webHandler(http.NotFoundHandler()).ServeHTTP(rr, req)
	id := rr.Header().Get(httpx.RequestIDHeader)
	if rr.Code != http.StatusMisdirectedRequest || id == "" {
		t.Fatalf("response = %d, request ID = %q", rr.Code, id)
	}
	assertLogged(t, hook, "rejecting request with unrecognized Host header", log.Fields{"request_id": id})
}

// The log can name a machine in the text of a connection error, not only in a field.
func TestDiagnosticsReportHidesRemoteMachines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ocman.log")
	line := `level=warning msg="remote: connect failed, retrying" error="remote: hello grpc://build-box.example.test:8230: rpc error: ` +
		`dial tcp 100.64.0.7:8230: lookup build-box.example.test on 10.0.0.1:53: no such host" hostname=buildhost name="My Builder" kept=yes` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := testServer(t).WithLogPath(path)
	srv.SetRemoteManager(remote.NewManager(srv.registry, srv.router(), srv.stateDB, ""))
	id, err := srv.stateDB.AddRemote(t.Context(), "grpc://build-box.example.test:8230", "token", "My Builder")
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.stateDB.SetRemoteHealth(t.Context(), id, "box", "offline", "buildhost", 0, 0); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	serveRoutes(t, srv, rr, httptest.NewRequest(http.MethodGet, "/api/diagnostics", nil))
	body := rr.Body.String()
	for _, secret := range []string{"build-box", "100.64.0.7", "10.0.0.1", "buildhost", "My Builder"} {
		if strings.Contains(body, secret) {
			t.Errorf("report names %q", secret)
		}
	}
	if !strings.Contains(body, "kept=yes") || !strings.Contains(body, "hello [remote 1]: rpc error") {
		t.Errorf("report = %s", body)
	}
}

// historyOnly is a connection that failed to start but has saved sessions.
type historyOnly struct{ *fakePlatform }

func (historyOnly) NativeAvailable(context.Context) bool { return false }

// A reader of the report has no database to look up a connection ID in.
func TestDiagnosticsReportNamesEachConnectionType(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ocman.log")
	srv := testServer(t).WithLogPath(path)
	srv.connectionStore = platformconnections.New(srv.stateDB)
	if _, err := srv.connectionStore.Initialize(t.Context(), platformconnections.Seed{}); err != nil {
		t.Fatal(err)
	}
	create := func(kind string, enabled bool) string {
		t.Helper()
		c, err := srv.connectionStore.Create(t.Context(), platformconnections.Input{
			Kind: kind, Name: "Secret " + kind, Configuration: "isolated", Directory: t.TempDir(), Enabled: enabled,
		})
		if err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	running, failed, disabled, removed, broken := create("claudecode", true), create("codex", true), create("claudecode", false), create("codex", true), create("opencode", true)
	if err := srv.connectionStore.Remove(t.Context(), removed); err != nil {
		t.Fatal(err)
	}
	register := func(id string, p platforms.Platform) {
		t.Helper()
		if err := srv.registry.RegisterConnection(platforms.ID(id), p); err != nil {
			t.Fatal(err)
		}
	}
	register(running, &fakePlatform{PlatformID: "claudecode"})
	register(broken, historyOnly{&fakePlatform{PlatformID: "opencode"}})
	register("r-owner:codex", &fakePlatform{PlatformID: "r-owner:codex"})
	register("r-owner:cnx_gone", &fakePlatform{PlatformID: "r-owner:opencode"})
	srv.registry.Unregister("r-owner:cnx_gone")
	if err := os.WriteFile(path, []byte("msg=lost directory=/data/"+removed+"/runtime\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	read := func() string {
		rr := httptest.NewRecorder()
		serveRoutes(t, srv, rr, httptest.NewRequest(http.MethodGet, "/api/diagnostics", nil))
		return rr.Body.String()
	}
	body := read()
	for _, want := range []string{
		running + " (claudecode): available", failed + " (codex): unavailable",
		disabled + " (claudecode): disabled", removed + " (codex): removed",
		broken + " (opencode): unavailable, history only", "r-owner:codex (codex): connected",
		"r-owner:cnx_gone (opencode): disconnected", "directory=/data/" + removed + "(codex)/runtime",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("report lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "Secret") {
		t.Errorf("report shows a connection's name:\n%s", body)
	}

	// The registry still knows what is running when the database does not answer.
	if err := srv.stateDB.Close(); err != nil {
		t.Fatal(err)
	}
	if body := read(); !strings.Contains(body, "connections could not be read") || !strings.Contains(body, running+" (claudecode): available") {
		t.Errorf("report without a database = %s", body)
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
	for _, want := range []string{"version: v1.2.3-test", "MCP listener", "opencode (opencode): "} {
		if !strings.Contains(rr.Body.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, rr.Body.String())
		}
	}
}
