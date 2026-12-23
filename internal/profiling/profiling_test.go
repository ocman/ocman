package profiling

import (
	"bytes"
	"compress/gzip"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func start(t *testing.T) *Server {
	t.Helper()
	s, err := Start("127.0.0.1:0")
	if err != nil || s == nil {
		t.Fatalf("Start: %v, %v", s, err)
	}
	t.Cleanup(s.Stop)
	return s
}

func get(t *testing.T, s *Server, path string) (int, []byte) {
	t.Helper()
	resp, err := http.Get("http://" + s.Addr() + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body
}

// profileText unzips a profile; its string table holds the function names.
func profileText(t *testing.T, body []byte) string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("not a gzipped profile: %v", err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestDisabledWithoutAddress(t *testing.T) {
	s, err := Start("")
	if s != nil || err != nil || s.Addr() != "" {
		t.Fatalf("Start(\"\") = %v, %v", s, err)
	}
	s.Stop()
}

func TestRefusesNonLoopbackAddress(t *testing.T) {
	for _, addr := range []string{":0", "0.0.0.0:0", "[::]:0", "192.0.2.1:6060", "ocman.example:6060", "127.0.0.1"} {
		if s, err := Start(addr); err == nil || s != nil {
			s.Stop()
			t.Errorf("Start(%q) = %v, %v, want an error", addr, s, err)
		}
	}
}

func TestBusyPortDisablesProfiling(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if s, err := Start(ln.Addr().String()); s != nil || err != nil {
		t.Fatalf("busy port: %v, %v", s, err)
	}
}

func TestYieldsToApplicationPorts(t *testing.T) {
	for _, tc := range []struct {
		addr, other string
		want        bool
	}{
		{"127.0.0.1:6060", "127.0.0.1:6060", true},
		{"127.0.0.1:6060", "0.0.0.0:6060", true},
		{"localhost:6060", ":6060", true},
		{"127.0.0.1:80", "127.0.0.1:http", true},
		{"127.0.0.1:6060", "127.0.0.1:8227", false},
		{"127.0.0.1:0", "127.0.0.1:0", false},
		{"127.0.0.1:6060", "", false},
	} {
		_, port, _ := net.SplitHostPort(tc.addr)
		if got := samePort(port, tc.other); got != tc.want {
			t.Errorf("samePort(%q, %q) = %v", tc.addr, tc.other, got)
		}
	}
	if s, err := Start("127.0.0.1:6060", "", "127.0.0.1:8228", "0.0.0.0:6060"); s != nil || err != nil {
		s.Stop()
		t.Fatalf("reserved port: %v, %v", s, err)
	}
}

func TestServesProfiles(t *testing.T) {
	s := start(t)
	for _, name := range []string{"heap", "allocs", "goroutine"} {
		code, body := get(t, s, "/debug/pprof/"+name)
		if code != http.StatusOK || profileText(t, body) == "" {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code, body := get(t, s, "/debug/pprof/goroutine?debug=2"); code != http.StatusOK || !strings.Contains(string(body), "profiling.serveSnapshot") {
		t.Errorf("goroutine text: %d %s", code, body)
	}
	for path, want := range map[string]int{
		"/debug/pprof/heap?seconds=5":          http.StatusBadRequest,
		"/debug/pprof/profile?seconds=0":       http.StatusBadRequest,
		"/debug/pprof/profile?seconds=301":     http.StatusBadRequest,
		"/debug/pprof/profile?seconds=forever": http.StatusBadRequest,
		"/debug/pprof/cmdline":                 http.StatusNotFound,
		"/debug/vars":                          http.StatusNotFound,
	} {
		if code, _ := get(t, s, path); code != want {
			t.Errorf("%s: %d, want %d", path, code, want)
		}
	}
}

//go:noinline
func burnCPU(stop *atomic.Bool) {
	for !stop.Load() {
	}
}

func TestCPUProfileResolvesGoFunctions(t *testing.T) {
	s := start(t)
	var stop atomic.Bool
	defer stop.Store(true)
	go burnCPU(&stop)
	code, body := get(t, s, "/debug/pprof/profile?seconds=1")
	if code != http.StatusOK || !strings.Contains(profileText(t, body), "profiling.burnCPU") {
		t.Fatalf("CPU profile: %d, %d bytes without burnCPU", code, len(body))
	}
}

// waitForCPUProfile returns once a CPU profile is running.
func waitForCPUProfile(t *testing.T, s *Server) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, body := get(t, s, "/debug/pprof/goroutine?debug=2"); strings.Contains(string(body), "profiling.serveCPU") {
			return
		}
	}
	t.Fatal("CPU profile did not start")
}

func TestStopEndsRunningCPUProfile(t *testing.T) {
	s := start(t)
	type result struct {
		body []byte
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + s.Addr() + "/debug/pprof/profile")
		if err != nil {
			got <- result{err: err}
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		got <- result{body, err}
	}()
	waitForCPUProfile(t, s)
	if code, _ := get(t, s, "/debug/pprof/profile?seconds=1"); code != http.StatusConflict {
		t.Errorf("second CPU profile: %d", code)
	}
	began := time.Now()
	s.Stop()
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("Stop took %v", took)
	}
	r := <-got
	if r.err != nil {
		t.Fatalf("interrupted profile: %v", r.err)
	}
	profileText(t, r.body)
	if conn, err := net.Dial("tcp", s.Addr()); err == nil {
		_ = conn.Close()
		t.Error("listener still accepts connections")
	}
}

func TestRejectsBrowserPagesAndForeignHosts(t *testing.T) {
	for _, tc := range []struct {
		name, host, peer, header, value string
		want                            int
	}{
		{name: "pprof", want: http.StatusOK},
		{name: "localhost", host: "localhost:6060", want: http.StatusOK},
		{name: "ipv6", host: "[::1]:6060", peer: "[::1]:5000", want: http.StatusOK},
		{name: "typed URL", header: "Sec-Fetch-Site", value: "none", want: http.StatusOK},
		{name: "rebound host", host: "evil.example:6060", want: http.StatusMisdirectedRequest},
		{name: "LAN host", host: "192.0.2.1:6060", want: http.StatusMisdirectedRequest},
		{name: "empty host", host: "-", want: http.StatusMisdirectedRequest},
		{name: "cross-site", header: "Sec-Fetch-Site", value: "cross-site", want: http.StatusForbidden},
		{name: "other local port", header: "Sec-Fetch-Site", value: "same-site", want: http.StatusForbidden},
		{name: "origin", header: "Origin", value: "http://127.0.0.1:6060", want: http.StatusForbidden},
		{name: "opaque origin", header: "Origin", value: "null", want: http.StatusForbidden},
		{name: "remote peer", peer: "192.0.2.1:5000", want: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/debug/pprof/heap", nil)
			r.Host, r.RemoteAddr = "127.0.0.1:6060", "127.0.0.1:5000"
			if tc.host != "" {
				r.Host = strings.TrimPrefix(tc.host, "-")
			}
			if tc.peer != "" {
				r.RemoteAddr = tc.peer
			}
			if tc.header != "" {
				r.Header.Set(tc.header, tc.value)
			}
			w := httptest.NewRecorder()
			handler().ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("got %d, want %d", w.Code, tc.want)
			}
		})
	}
}
