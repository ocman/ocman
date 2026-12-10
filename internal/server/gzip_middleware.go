package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
)

const gzipMinBytes = 1024

var responseGzipPool = sync.Pool{New: func() any {
	w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	return w
}}

// withGzip compresses eligible HTTP responses (>= 1 KiB, compressible MIME type)
// when the client advertises gzip support. It skips SSE streams, WebSocket
// upgrades, Range requests, HEAD requests, and responses that already set
// Content-Encoding (such as pre-compressed sidebar snapshots).
func withGzip(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead ||
			r.Header.Get("Range") != "" ||
			r.Header.Get("Upgrade") != "" ||
			!acceptsSnapshotGzip(r.Header.Values("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w}
		defer gw.finish()
		next.ServeHTTP(gw, r)
	})
}

type gzipResponseWriter struct {
	http.ResponseWriter
	buf        bytes.Buffer
	gz         *gzip.Writer
	status     int
	wroteHdr   bool
	decided    bool
	compress   bool
}

func (w *gzipResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *gzipResponseWriter) WriteHeader(status int) {
	if w.wroteHdr {
		return
	}
	w.status = status
	w.wroteHdr = true
	// Status codes that never carry a body or are partial must pass through directly.
	if status < http.StatusOK || status == http.StatusNoContent || status == http.StatusNotModified || status == http.StatusPartialContent {
		w.decided = true
		w.ResponseWriter.WriteHeader(status)
		return
	}
	// If the handler already selected an encoding, owns its own snapshot
	// encoding/validator policy, or is starting an SSE stream, bypass
	// buffering immediately so streaming flushes and exact Content-Length /
	// strong ETag invariants stay intact.
	h := w.Header()
	if h.Get("Content-Encoding") != "" ||
		h.Get("X-Ocman-Snapshot-Age-Ms") != "" ||
		strings.HasPrefix(strings.ToLower(h.Get("Content-Type")), "text/event-stream") {
		w.decided = true
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *gzipResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHdr {
		w.WriteHeader(http.StatusOK)
	}
	if w.decided {
		if w.compress {
			return w.gz.Write(p)
		}
		return w.ResponseWriter.Write(p)
	}
	// Buffer up to gzipMinBytes so tiny responses avoid gzip framing overhead.
	if w.buf.Len()+len(p) < gzipMinBytes {
		return w.buf.Write(p)
	}
	w.decide(true, p)
	if w.compress {
		if w.buf.Len() > 0 {
			if _, err := w.gz.Write(w.buf.Bytes()); err != nil {
				return 0, err
			}
			w.buf.Reset()
		}
		return w.gz.Write(p)
	}
	if w.buf.Len() > 0 {
		if _, err := w.ResponseWriter.Write(w.buf.Bytes()); err != nil {
			return 0, err
		}
		w.buf.Reset()
	}
	return w.ResponseWriter.Write(p)
}

func (w *gzipResponseWriter) Flush() {
	_ = w.FlushError()
}

// FlushError implements http.ResponseController's flush hook so streaming
// writers (e.g. SSE pumps) observe real flush errors instead of silent success.
func (w *gzipResponseWriter) FlushError() error {
	if !w.decided {
		if !w.wroteHdr {
			w.WriteHeader(http.StatusOK)
		}
		// Flushing before hitting gzipMinBytes means streaming or small response;
		// pass through uncompressed.
		w.decide(false, nil)
		if w.buf.Len() > 0 {
			_, err := w.ResponseWriter.Write(w.buf.Bytes())
			w.buf.Reset()
			if err != nil {
				return err
			}
		}
	} else if w.compress && w.gz != nil {
		if err := w.gz.Flush(); err != nil {
			return err
		}
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *gzipResponseWriter) decide(allowCompress bool, sample []byte) {
	w.decided = true
	h := w.Header()
	if !allowCompress ||
		h.Get("Content-Encoding") != "" ||
		h.Get("X-Ocman-Snapshot-Age-Ms") != "" ||
		!isCompressibleContentType(h.Get("Content-Type"), w.buf.Bytes(), sample) {
		w.ResponseWriter.WriteHeader(w.status)
		return
	}
	w.compress = true
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	addVaryHeader(h, "Accept-Encoding")
	if etag := h.Get("ETag"); etag != "" && !strings.HasPrefix(etag, "W/") {
		h.Set("ETag", "W/"+etag)
	}
	w.ResponseWriter.WriteHeader(w.status)
	gz := responseGzipPool.Get().(*gzip.Writer)
	gz.Reset(w.ResponseWriter)
	w.gz = gz
}

func (w *gzipResponseWriter) finish() {
	if !w.decided {
		if w.wroteHdr || w.buf.Len() > 0 {
			if !w.wroteHdr {
				w.status = http.StatusOK
				w.wroteHdr = true
			}
			w.decided = true
			w.ResponseWriter.WriteHeader(w.status)
			if w.buf.Len() > 0 {
				_, _ = w.ResponseWriter.Write(w.buf.Bytes())
				w.buf.Reset()
			}
		}
		return
	}
	if w.compress && w.gz != nil {
		_ = w.gz.Close()
		w.gz.Reset(io.Discard)
		responseGzipPool.Put(w.gz)
		w.gz = nil
	}
}

func isCompressibleContentType(ct string, prefix, extra []byte) bool {
	if ct == "" {
		if len(prefix) > 0 {
			ct = http.DetectContentType(prefix)
		} else if len(extra) > 0 {
			ct = http.DetectContentType(extra)
		}
	}
	mime, _, _ := strings.Cut(ct, ";")
	mime = strings.ToLower(strings.TrimSpace(mime))
	if mime == "text/event-stream" {
		return false
	}
	if strings.HasPrefix(mime, "text/") {
		return true
	}
	switch mime {
	case "application/json",
		"application/javascript",
		"application/x-javascript",
		"application/xml",
		"application/xhtml+xml",
		"application/wasm",
		"image/svg+xml":
		return true
	}
	return strings.HasSuffix(mime, "+json") || strings.HasSuffix(mime, "+xml")
}

func addVaryHeader(h http.Header, token string) {
	for _, existing := range h.Values("Vary") {
		for part := range strings.SplitSeq(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return
			}
		}
	}
	h.Add("Vary", token)
}
