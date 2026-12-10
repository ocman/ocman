package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/startup"
)

type startupFailureModule struct{}

func (startupFailureModule) Name() string                { return "failing-test-module" }
func (startupFailureModule) Routes(module.Router)        {}
func (startupFailureModule) Start(context.Context) error { return errors.New("module start failed") }

type startupModulePlatform struct {
	*fakePlatform
	mod module.Module
}

func (p *startupModulePlatform) SidebarModule() module.Module { return p.mod }

type startupBodyModule struct{ entered chan struct{} }

func (*startupBodyModule) Name() string { return "unfinished-body" }
func (m *startupBodyModule) Routes(r module.Router) {
	r.Handle("POST /api/test-slow-body", func(_ http.ResponseWriter, r *http.Request) {
		close(m.entered)
		_, _ = io.Copy(io.Discard, r.Body)
	})
}

func TestGatewayReadinessTracksSessionPreparation(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("fail=%t", fail), func(t *testing.T) {
			t.Setenv("OCMAN_PLUGIN_DIR", t.TempDir())
			started, release := make(chan struct{}), make(chan struct{})
			s := testServer(t).WithSessionPreparation(func(ctx context.Context) error {
				startup.Report(ctx, "Migrating session references", 1, 3)
				close(started)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-release:
				}
				if fail {
					return errors.New("test migration failed")
				}
				return nil
			})
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() {
				done <- startup.Run(ctx, ln, fstest.MapFS{}, func(ctx context.Context) error { return s.StartOnListener(ctx, ln) })
			}()
			defer func() { cancel(); joinPreparationTestServer(t, done) }()
			base := "http://" + ln.Addr().String()
			client := &http.Client{Transport: unpooledTransport(), Timeout: time.Second}
			get := func(path string) *http.Response {
				t.Helper()
				resp, err := client.Get(base + path)
				if err != nil {
					t.Fatal(err)
				}
				return resp
			}
			// Task status must be served by the application, not the pre-app gateway.
			for deadline := time.Now().Add(5 * time.Second); ; {
				resp := get("/api/background-tasks")
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("task status unavailable: %s", resp.Status)
				}
				time.Sleep(5 * time.Millisecond)
			}
			readProgress := func() startup.Snapshot {
				t.Helper()
				resp := get("/api/startup")
				defer resp.Body.Close()
				var p startup.Snapshot
				if err := json.NewDecoder(resp.Body).Decode(&p); resp.StatusCode != http.StatusOK || err != nil {
					t.Fatalf("startup progress unavailable: %s %v", resp.Status, err)
				}
				return p
			}
			preparationHTTP(t, base+"/api/sessions", http.StatusServiceUnavailable)
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("session preparation did not start")
			}
			if p := readProgress(); p.State != "starting" || p.Phase != "Migrating session references" || p.Completed != 1 || p.Total != 3 {
				t.Errorf("startup progress while session routes are fenced: %+v", p)
			}
			close(release)
			want, code := "ready", http.StatusOK
			if fail {
				want, code = "failed", http.StatusServiceUnavailable
			}
			for deadline := time.Now().Add(5 * time.Second); ; {
				p := readProgress()
				if p.State == want {
					break
				}
				if p.State != "starting" || time.Now().After(deadline) {
					t.Fatalf("startup progress after preparation: %+v, want %s", p, want)
				}
				time.Sleep(5 * time.Millisecond)
			}
			preparationHTTP(t, base+"/api/sessions", code)
			preparationHTTP(t, base+"/api/background-tasks", http.StatusOK)
		})
	}
}

func TestGatewayRetainsFailurePageAfterActualModuleStartFailure(t *testing.T) {
	t.Setenv("OCMAN_PLUGIN_DIR", t.TempDir())
	s := testServer(t)
	s.registry.Register(&startupModulePlatform{fakePlatform: &fakePlatform{}, mod: startupFailureModule{}})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- startup.Run(ctx, ln, fstest.MapFS{"index.html": {Data: []byte("shell")}}, func(ctx context.Context) error { return s.StartOnListener(ctx, ln) })
	}()
	client := &http.Client{Transport: unpooledTransport(), Timeout: time.Second}
	for deadline := time.Now().Add(5 * time.Second); ; {
		select {
		case err := <-done:
			t.Fatalf("module failure closed gateway: %v", err)
		default:
		}
		resp, err := client.Get("http://" + ln.Addr().String() + "/api/startup")
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if strings.Contains(string(body), `"failed"`) {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("failure UI unavailable", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "module start failed") {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("gateway failed to stop")
	}
}

func TestGatewayCancellationBoundsUnfinishedRequestBody(t *testing.T) {
	old := shutdownTimeout
	shutdownTimeout = 20 * time.Millisecond
	defer func() { shutdownTimeout = old }()
	t.Setenv("OCMAN_PLUGIN_DIR", t.TempDir())
	// Repeat to exercise both ready select branches at cancellation.
	for range 4 {
		s := testServer(t)
		bodyModule := &startupBodyModule{entered: make(chan struct{})}
		s.registry.Register(&startupModulePlatform{fakePlatform: &fakePlatform{}, mod: bodyModule})
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- startup.Run(ctx, ln, fstest.MapFS{"index.html": {Data: []byte("shell")}}, func(ctx context.Context) error { return s.StartOnListener(ctx, ln) })
		}()
		client := &http.Client{Timeout: time.Second}
		for deadline := time.Now().Add(5 * time.Second); ; {
			resp, err := client.Get("http://" + ln.Addr().String() + "/api/system/stats")
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode != http.StatusServiceUnavailable {
					break
				}
			}
			if time.Now().After(deadline) {
				cancel()
				t.Fatal("startup timed out")
			}
			time.Sleep(time.Millisecond)
		}
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		_, _ = fmt.Fprintf(conn, "POST /api/test-slow-body HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: 1000\r\n\r\n{")
		select {
		case <-bodyModule.entered:
		case <-time.After(5 * time.Second):
			conn.Close()
			cancel()
			<-done
			t.Fatal("unfinished body was never admitted")
		}
		cancel()
		select {
		case err := <-done:
			if err != nil {
				conn.Close()
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			conn.Close()
			<-done
			t.Fatal("unfinished body bypassed bounded gateway shutdown")
		}
		conn.Close()
	}
}

func TestClosedServeChannelStillShutsDownAdmittedBody(t *testing.T) {
	old := shutdownTimeout
	shutdownTimeout = time.Millisecond
	defer func() { shutdownTimeout = old }()
	for range 20 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		entered, finished := make(chan struct{}), make(chan struct{})
		srv := newHTTPServer(ln.Addr().String(), http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			close(entered)
			_, _ = io.Copy(io.Discard, r.Body)
			close(finished)
		}))
		go func() { _ = srv.Serve(ln) }()
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fmt.Fprintf(conn, "POST / HTTP/1.1\r\nHost: localhost\r\nContent-Length: 100\r\n\r\n{")
		<-entered
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		errCh := make(chan error)
		close(errCh)
		err = awaitHTTP(ctx, srv, errCh)
		select {
		case <-finished:
		case <-time.After(100 * time.Millisecond):
			srv.Close()
			conn.Close()
			<-finished
			t.Fatal("closed serve channel bypassed bounded HTTP shutdown")
		}
		srv.Close()
		conn.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
}
