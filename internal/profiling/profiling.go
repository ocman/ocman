// Package profiling owns the opt-in, loopback-only Go profile listener
// (-pprof-addr). It serves CPU, heap, allocs and goroutine profiles to
// `go tool pprof` and is off unless an address is configured.
package profiling

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime/pprof"
	"strconv"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
)

const (
	defaultCPUSeconds = 30
	maxCPUSeconds     = 300
	shutdownTimeout   = 2 * time.Second
)

// Server is a running profile listener. A nil Server is a disabled one.
type Server struct {
	http   *http.Server
	addr   string
	cancel context.CancelFunc
	done   chan struct{}
}

// Start serves profiles on addr, or returns nil when addr is empty. An address
// that is not loopback is an error, so callers can refuse to start. A failed
// bind only logs: a busy diagnostic port must not keep ocman down. For the same
// reason it yields to reserved, the addresses ocman's own listeners bind later.
func Start(addr string, reserved ...string) (*Server, error) {
	if addr == "" {
		return nil, nil
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid -pprof-addr %q: %w", addr, err)
	}
	if !isLoopbackHost(host) {
		return nil, fmt.Errorf("refusing -pprof-addr %q: Go profiles may only be served on a loopback address such as 127.0.0.1:6060", addr)
	}
	for _, other := range reserved {
		if samePort(port, other) {
			log.WithFields(log.Fields{"addr": addr, "conflict": other}).Warn("profiling: -pprof-addr uses the port of another ocman listener, Go profiling disabled")
			return nil, nil
		}
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.WithError(err).WithField("addr", addr).Warn("profiling: cannot bind -pprof-addr, Go profiling disabled")
		return nil, nil
	}
	// "localhost" is resolved by the system, so check what was really bound.
	if bound := ln.Addr().String(); !isLoopbackPeer(bound) {
		_ = ln.Close()
		return nil, fmt.Errorf("refusing -pprof-addr %q: it resolved to non-loopback address %s", addr, bound)
	}
	return serve(ln), nil
}

func serve(ln net.Listener) *Server {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{addr: ln.Addr().String(), cancel: cancel, done: make(chan struct{})}
	s.http = &http.Server{
		Handler:           handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// No WriteTimeout: a CPU profile only answers once it has finished.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go func() {
		defer close(s.done)
		log.WithField("addr", s.addr).Info("profiling: Go profile listener started")
		if err := s.http.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			log.WithError(err).WithField("addr", s.addr).Warn("profiling: Go profile listener stopped")
		}
	}()
	return s
}

// Addr is the bound address, or empty when profiling is disabled.
func (s *Server) Addr() string {
	if s == nil {
		return ""
	}
	return s.addr
}

// Stop ends a running CPU profile early, closes the listener and waits for it.
func (s *Server) Stop() {
	if s == nil {
		return
	}
	s.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := s.http.Shutdown(ctx); err != nil {
		_ = s.http.Close()
	}
	<-s.done
}

// handler deliberately uses runtime/pprof rather than net/http/pprof. Importing
// the latter registers its handlers on http.DefaultServeMux, including
// /debug/pprof/cmdline, whose arguments can hold a password.
func handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /debug/pprof/profile", serveCPU)
	for _, name := range []string{"heap", "allocs", "goroutine"} {
		mux.HandleFunc("GET /debug/pprof/"+name, func(w http.ResponseWriter, r *http.Request) { serveSnapshot(w, r, name) })
	}
	return localToolsOnly(mux)
}

// localToolsOnly keeps web pages away from the listener. The Host check stops
// DNS rebinding. Browsers label requests made by a page with Origin or
// Sec-Fetch-Site; pprof and curl send neither, and "none" is a typed URL.
func localToolsOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		if !isLoopbackHost((&url.URL{Host: r.Host}).Hostname()) {
			http.Error(w, "misdirected request", http.StatusMisdirectedRequest)
			return
		}
		site := r.Header.Get("Sec-Fetch-Site")
		if !isLoopbackPeer(r.RemoteAddr) || len(r.Header.Values("Origin")) > 0 || (site != "" && site != "none") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func serveCPU(w http.ResponseWriter, r *http.Request) {
	seconds := defaultCPUSeconds
	if raw := r.FormValue("seconds"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxCPUSeconds {
			http.Error(w, fmt.Sprintf("seconds must be between 1 and %d", maxCPUSeconds), http.StatusBadRequest)
			return
		}
		seconds = n
	}
	// Set before starting: the profiler may write from its own goroutine.
	w.Header().Set("Content-Type", "application/octet-stream")
	if err := pprof.StartCPUProfile(w); err != nil {
		http.Error(w, "a CPU profile is already running", http.StatusConflict)
		return
	}
	defer pprof.StopCPUProfile()
	timer := time.NewTimer(time.Duration(seconds) * time.Second)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-r.Context().Done(): // client gone or ocman stopping
	}
}

func serveSnapshot(w http.ResponseWriter, r *http.Request, name string) {
	if r.FormValue("seconds") != "" {
		http.Error(w, "seconds is only supported for CPU profiles; compare two snapshots with go tool pprof -base", http.StatusBadRequest)
		return
	}
	debug, _ := strconv.Atoi(r.FormValue("debug"))
	contentType := "application/octet-stream"
	if debug > 0 {
		contentType = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	if err := pprof.Lookup(name).WriteTo(w, debug); err != nil {
		log.WithError(err).WithField("profile", name).Debug("profiling: writing profile")
	}
}

// samePort ignores the hosts, since a wildcard or "localhost" bind can overlap
// any loopback address. Port 0 never conflicts: the system picks a free one.
func samePort(port, addr string) bool {
	_, other, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	a, errA := net.LookupPort("tcp", port)
	b, errB := net.LookupPort("tcp", other)
	return errA == nil && errB == nil && a != 0 && a == b
}

func isLoopbackHost(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
}

// isLoopbackPeer takes a numeric host:port, never a name.
func isLoopbackPeer(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	ip := net.ParseIP(host)
	return err == nil && ip != nil && ip.IsLoopback()
}
