package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"strconv"
	"strings"
	"sync"
)

func snapshotWireETag(tag string, weak bool) string {
	if weak {
		return "W/" + tag
	}
	return tag
}

func acceptsSnapshotGzip(values []string) bool {
	var wildcard bool
	for _, value := range values {
		for coding := range strings.SplitSeq(value, ",") {
			name, params, _ := strings.Cut(coding, ";")
			name = strings.TrimSpace(name)
			if !strings.EqualFold(name, "gzip") && name != "*" {
				continue
			}
			allowed := true
			for param := range strings.SplitSeq(params, ";") {
				key, value, ok := strings.Cut(param, "=")
				if !ok || !strings.EqualFold(strings.TrimSpace(key), "q") {
					continue
				}
				q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				allowed = err == nil && q > 0 && q <= 1
			}
			if name != "*" {
				return allowed
			}
			wildcard = allowed
		}
	}
	return wildcard
}

var sidebarGzip = sync.Pool{New: func() any {
	w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	return w
}}

func gzipSnapshot(body []byte) []byte {
	var out bytes.Buffer
	w := sidebarGzip.Get().(*gzip.Writer)
	w.Reset(&out)
	// Writes to bytes.Buffer cannot fail.
	_, _ = w.Write(body)
	_ = w.Close()
	w.Reset(io.Discard)
	sidebarGzip.Put(w)
	return out.Bytes()
}
