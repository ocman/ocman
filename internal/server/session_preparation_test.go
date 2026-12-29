package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/tasksvc"
)

type preparationLifetimeModule struct {
	resourceModule
	stopped chan struct{}
}

func (m *preparationLifetimeModule) Run(ctx context.Context) {
	<-ctx.Done()
	close(m.stopped)
}

func startPreparationTestServer(t *testing.T, srv *Server) (string, context.CancelFunc, <-chan error) {
	t.Helper()
	t.Setenv("OCMAN_PLUGIN_DIR", t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.StartOnListener(ctx, ln) }()
	return "http://" + ln.Addr().String(), cancel, done
}

// unpooledTransport is for test clients that retry with a short timeout and
// then join a server on its graceful-shutdown bound. net/http keeps dialing
// after a request times out and parks the late connection in the idle pool. It
// never sends a request, so the server sees it in StateNew, which Shutdown only
// treats as idle after 5s: as long as StartOnListener's graceful bound.
func unpooledTransport() *http.Transport {
	return &http.Transport{DisableKeepAlives: true}
}

func preparationHTTP(t *testing.T, url string, status int) {
	t.Helper()
	preparationHTTPVia(t, unpooledTransport(), url, status)
}

func preparationHTTPVia(t *testing.T, tr http.RoundTripper, url string, status int) {
	t.Helper()
	client := &http.Client{Transport: tr, Timeout: 300 * time.Millisecond}
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode != status {
				t.Fatalf("%s: got HTTP %d, want %d", url, resp.StatusCode, status)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func joinPreparationTestServer(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not join preparation and session workers")
	}
}

// Under CPU contention a dial can complete after its request timed out and a
// retry succeeded on a fresh connection. That late connection must not keep
// the server's graceful shutdown waiting.
func TestPreparationHTTPDoesNotStrandLateDials(t *testing.T) {
	srv := testServer(t)
	tr := unpooledTransport()
	dial := (&net.Dialer{}).DialContext
	var starved atomic.Bool
	late := make(chan struct{})
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil || starved.Swap(true) {
			return conn, err
		}
		time.Sleep(400 * time.Millisecond) // a starved dial goroutine
		return &closeSignalConn{Conn: conn, closed: late}, nil
	}
	url, cancel, done := startPreparationTestServer(t, srv)
	defer func() { cancel(); joinPreparationTestServer(t, done) }()
	preparationHTTPVia(t, tr, url+"/api/auth/me", http.StatusOK)
	select {
	case <-late:
	case <-time.After(5 * time.Second):
		t.Fatal("late connection stayed open without a request")
	}
}

type closeSignalConn struct {
	net.Conn
	closed chan struct{}
	once   sync.Once
}

func (c *closeSignalConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

func TestHistoricalPreparationDoesNotBlockHTTPOrTaskStatus(t *testing.T) {
	srv := testServer(t)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	srv.WithSessionPreparation(func(ctx context.Context) error {
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	resource := &preparationLifetimeModule{stopped: make(chan struct{})}
	srv.registry.Register(&startupModulePlatform{fakePlatform: &fakePlatform{}, mod: resource})
	url, cancel, done := startPreparationTestServer(t, srv)
	defer func() { cancel(); unblock(); joinPreparationTestServer(t, done) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("historical work did not start")
	}
	preparationHTTP(t, url+"/api/auth/me", http.StatusOK)
	preparationHTTP(t, url+"/api/background-tasks", http.StatusOK)
	preparationHTTP(t, url+"/api/doctor", http.StatusOK)
	preparationHTTP(t, url+"/api/platform-connections/onboarding?remoteId=local", http.StatusOK)
	preparationHTTP(t, url+"/api/sessions", http.StatusServiceUnavailable)
	preparationHTTP(t, url+"/mcp", http.StatusServiceUnavailable)
	if resource.opened.Load() != 0 {
		t.Fatal("session module started while legacy keys were being rewritten")
	}
	tasks, err := srv.taskManager().List(t.Context(), tasksvc.Running, "session.preparation", 10)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("preparation is not a visible background task: %+v %v", tasks, err)
	}
	unblock()
	select {
	case <-srv.sessionPreparation.readyCh:
	case <-time.After(5 * time.Second):
		t.Fatal("session admission did not open after preparation")
	}
	preparationHTTP(t, url+"/api/sessions", http.StatusOK)
	if resource.opened.Load() != 1 {
		t.Fatal("session module did not start exactly once")
	}
	select {
	case <-resource.stopped:
		t.Fatal("session worker inherited the completed task's cancelled context")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestPreparationShutdownJoinsAdmittedMigration(t *testing.T) {
	srv := testServer(t)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	srv.WithSessionPreparation(func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		<-release
		return ctx.Err()
	})
	url, cancel, done := startPreparationTestServer(t, srv)
	defer cancel()
	preparationHTTP(t, url+"/api/auth/me", http.StatusOK)
	<-started
	cancel()
	select {
	case err := <-done:
		t.Fatalf("server returned before migration released its databases: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	unblock()
	joinPreparationTestServer(t, done)
}

func TestPreparationFailureKeepsSessionAdmissionClosed(t *testing.T) {
	srv := testServer(t).WithSessionPreparation(func(context.Context) error { return errors.New("identity collision") })
	url, cancel, done := startPreparationTestServer(t, srv)
	defer func() { cancel(); joinPreparationTestServer(t, done) }()
	preparationHTTP(t, url+"/api/auth/me", http.StatusOK)
	preparationHTTP(t, url+"/api/sessions", http.StatusServiceUnavailable)
	for deadline := time.Now().Add(5 * time.Second); ; {
		tasks, err := srv.taskManager().List(t.Context(), tasksvc.Failed, "session.preparation", 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(tasks) == 1 {
			if tasks[0].Error != "identity collision" || srv.SessionsReady() {
				t.Fatalf("failed preparation lost failure or opened admission: %+v", tasks)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("preparation failure was not persisted")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Persisted lists stay readable during preparation so the UI shows what it
// already has; anything that can reach native adapters or mutate stays fenced.
func TestPreparationAdmitsPersistedReads(t *testing.T) {
	srv := &Server{}
	srv.WithSessionPreparation(func(context.Context) error { return nil })
	h := srv.withSessionReadiness(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for _, tc := range []struct {
		method, target string
		want           int
	}{
		{http.MethodGet, "/api/sessions?view=sidebar&limit=0", http.StatusNoContent},
		{http.MethodGet, "/api/projects", http.StatusNoContent},
		{http.MethodGet, "/api/sessions", http.StatusServiceUnavailable},
		{http.MethodGet, "/api/sessions?view=running-count", http.StatusServiceUnavailable},
		{http.MethodGet, "/api/session/abc", http.StatusServiceUnavailable},
		{http.MethodGet, "/api/events", http.StatusServiceUnavailable},
		{http.MethodPost, "/api/sessions?view=sidebar", http.StatusServiceUnavailable},
		{http.MethodPost, "/api/projects", http.StatusServiceUnavailable},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.target, nil))
		if w.Code != tc.want {
			t.Errorf("%s %s: got %d, want %d", tc.method, tc.target, w.Code, tc.want)
		}
	}
}

func TestDedicatedMCPFailsClosedUntilPrepared(t *testing.T) {
	srv := &Server{}
	srv.WithSessionPreparation(func(context.Context) error { return nil })
	h := srv.withMCPReadiness(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for _, ready := range []bool{false, true} {
		srv.sessionPreparation.prepared.Store(ready)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hook", nil))
		want := http.StatusServiceUnavailable
		if ready {
			want = http.StatusNoContent
		}
		if w.Code != want {
			t.Fatalf("ready=%v: got %d, want %d", ready, w.Code, want)
		}
	}
}
