package server

import (
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWithGzipCompressesEligibleResponses(t *testing.T) {
	payload := strings.Repeat(`{"session":"abc","title":"hello world"}`, 80)
	h := withGzip(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"v1"`)
		_, _ = io.WriteString(w, payload)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/session/1", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if got := rec.Header().Get("ETag"); got != `W/"v1"` {
		t.Fatalf("ETag = %q, want weak ETag", got)
	}
	if got := rec.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
		t.Fatalf("Vary = %q, want Accept-Encoding", got)
	}
	gr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer gr.Close()
	decoded, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("read gzip: %v", err)
	}
	if string(decoded) != payload {
		t.Fatalf("decoded length = %d, want %d", len(decoded), len(payload))
	}
}

func TestWithGzipSkipsIneligibleRequestsAndResponses(t *testing.T) {
	large := strings.Repeat("a", 2048)
	cases := []struct {
		name        string
		method      string
		reqHeaders  map[string]string
		contentType string
		preEncoded  string
		status      int
		body        string
		flushEarly  bool
	}{
		{
			name:        "small response",
			method:      http.MethodGet,
			reqHeaders:  map[string]string{"Accept-Encoding": "gzip"},
			contentType: "application/json",
			body:        `{"ok":true}`,
		},
		{
			name:        "no accept-encoding",
			method:      http.MethodGet,
			contentType: "application/json",
			body:        large,
		},
		{
			name:        "range request",
			method:      http.MethodGet,
			reqHeaders:  map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-10"},
			contentType: "text/plain",
			body:        large,
		},
		{
			name:        "head request",
			method:      http.MethodHead,
			reqHeaders:  map[string]string{"Accept-Encoding": "gzip"},
			contentType: "text/plain",
		},
		{
			name:        "sse stream",
			method:      http.MethodGet,
			reqHeaders:  map[string]string{"Accept-Encoding": "gzip"},
			contentType: "text/event-stream",
			body:        large,
		},
		{
			name:        "binary image",
			method:      http.MethodGet,
			reqHeaders:  map[string]string{"Accept-Encoding": "gzip"},
			contentType: "image/png",
			body:        large,
		},
		{
			name:        "already encoded",
			method:      http.MethodGet,
			reqHeaders:  map[string]string{"Accept-Encoding": "gzip"},
			contentType: "application/json",
			preEncoded:  "gzip",
			body:        large,
		},
		{
			name:        "early flush streaming",
			method:      http.MethodGet,
			reqHeaders:  map[string]string{"Accept-Encoding": "gzip"},
			contentType: "text/plain",
			body:        "chunk1",
			flushEarly:  true,
		},
		{
			name:       "not modified",
			method:     http.MethodGet,
			reqHeaders: map[string]string{"Accept-Encoding": "gzip"},
			status:     http.StatusNotModified,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := withGzip(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.contentType != "" {
					w.Header().Set("Content-Type", tc.contentType)
				}
				if tc.preEncoded != "" {
					w.Header().Set("Content-Encoding", tc.preEncoded)
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
					return
				}
				_, _ = io.WriteString(w, tc.body)
				if tc.flushEarly {
					w.(http.Flusher).Flush()
				}
			}))
			req := httptest.NewRequest(tc.method, "/test", nil)
			for k, v := range tc.reqHeaders {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if tc.preEncoded != "" {
				if rec.Header().Get("Content-Encoding") != tc.preEncoded {
					t.Fatalf("Content-Encoding = %q, want %q", rec.Header().Get("Content-Encoding"), tc.preEncoded)
				}
				if rec.Body.String() != tc.body {
					t.Fatalf("pre-encoded body was modified")
				}
				return
			}
			if got := rec.Header().Get("Content-Encoding"); got != "" {
				t.Fatalf("Content-Encoding = %q, want empty", got)
			}
			if tc.status == 0 && rec.Body.String() != tc.body {
				t.Fatalf("body mismatch: got %d bytes, want %d", rec.Body.Len(), len(tc.body))
			}
		})
	}
}

func TestWithGzipBypassesSnapshotResponses(t *testing.T) {
	payload := strings.Repeat(`{"id":"s1","status":"waiting"}`, 80)
	h := withGzip(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Ocman-Snapshot-Age-Ms", "0")
		w.Header().Set("ETag", `"strong-tag"`)
		w.Header().Set("Content-Length", "2480")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, payload)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/sessions/notify", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected snapshot response to remain uncompressed, got %q", rec.Header().Get("Content-Encoding"))
	}
	if got := rec.Header().Get("ETag"); got != `"strong-tag"` {
		t.Fatalf("ETag = %q, want strong tag preserved", got)
	}
	if rec.Header().Get("Content-Length") != "2480" {
		t.Fatalf("Content-Length = %q, want 2480", rec.Header().Get("Content-Length"))
	}
}

type failingFlushWriter struct {
	http.ResponseWriter
	err error
}

func (f *failingFlushWriter) FlushError() error { return f.err }

func TestGzipResponseWriterPropagatesFlushError(t *testing.T) {
	want := errors.New("broken pipe")
	base := &failingFlushWriter{ResponseWriter: httptest.NewRecorder(), err: want}
	gw := &gzipResponseWriter{ResponseWriter: base}
	gw.Header().Set("Content-Type", "text/event-stream")
	gw.WriteHeader(http.StatusOK)
	if err := http.NewResponseController(gw).Flush(); !errors.Is(err, want) {
		t.Fatalf("Flush() err = %v, want %v", err, want)
	}
}
