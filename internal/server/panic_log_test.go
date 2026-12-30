package server

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

// A handler panic used to reach only net/http's own logger, so it was missing
// from the log file, and the client saw a dropped connection.
func TestHandlerPanicIsLoggedAndAnswered(t *testing.T) {
	hook := logtest.NewGlobal()
	defer log.StandardLogger().ReplaceHooks(make(log.LevelHooks))

	h := withRequestID(withRequestTiming(withPanicLog(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("private prompt text")
	}))))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/api/sessions", nil))

	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rr.Code)
	}
	assertLogged(t, hook, "request handler panicked", log.Fields{"path": "/api/sessions", "method": "POST", "type": "string"})
	assertLogged(t, hook, "request failed", log.Fields{"path": "/api/sessions", "status": 500})
	for _, entry := range hook.AllEntries() {
		line, err := entry.String()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(line, "private prompt text") {
			t.Fatalf("panic value was logged: %s", line)
		}
		if entry.Message == "request handler panicked" && !strings.Contains(line, "TestHandlerPanicIsLoggedAndAnswered") {
			t.Fatalf("no stack: %s", line)
		}
	}
}

// A response that has started cannot become a 500, so the connection drops, and
// a deliberate abort is not a crash.
func TestHandlerPanicAbortsAStartedResponse(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		logged  bool
	}{
		{"after a write", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "partial"); panic("boom") }, true},
		{"after a flush", func(w http.ResponseWriter, _ *http.Request) { w.(http.Flusher).Flush(); panic("boom") }, true},
		{"after a hijack", func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
			panic("boom")
		}, true},
		{"deliberate abort", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hook := logtest.NewGlobal()
			defer log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			handled := make(chan struct{})
			logged := withPanicLog(tc.handler)
			srv := newHTTPServer(ln.Addr().String(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(handled)
				logged.ServeHTTP(w, r)
			}))
			go func() { _ = srv.Serve(ln) }()
			defer srv.Close()
			client := &http.Client{Timeout: 5 * time.Second}
			resp, err := client.Get("http://" + ln.Addr().String())
			if err == nil {
				_, err = io.ReadAll(resp.Body)
				_ = resp.Body.Close()
			}
			if err == nil {
				t.Fatal("the truncated response looked complete")
			}
			// The client can see the connection drop before the panic is logged.
			select {
			case <-handled:
			case <-time.After(5 * time.Second):
				t.Fatal("the handler did not finish")
			}
			if got := len(hook.AllEntries()) == 1; got != tc.logged {
				t.Fatalf("logged = %v, want %v: %v", got, tc.logged, hook.AllEntries())
			}
		})
	}
}
