package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
)

func TestSidebarResponseEncodingPreservesRowsAndFreshness(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	p := &compactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "opencode"}, rows: []db.Session{
		{ID: "new", TimeUpdated: 20, Platform: "opencode", Status: db.StatusWaiting, PendingQuestion: true},
		{ID: "old", TimeUpdated: 10, Platform: "opencode", Pinned: true, ParentID: "new", Archived: true, Title: strings.Repeat("historical session title ", 200)},
	}}
	reg.Register(p)
	request := func(accept, etag string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/sessions?view=sidebar&limit=1&sticky=1", nil)
		r.Header.Set("Accept-Encoding", accept)
		r.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		s.handleSessions(w, r)
		return w
	}
	plain := request("br, *;q=1, gzip;q=0", "")
	encoded := request("br, gzip;q=0.8", "")
	if plain.Code != 200 || plain.Header().Get("Content-Encoding") != "" || encoded.Code != 200 || encoded.Header().Get("Content-Encoding") != "gzip" || encoded.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("identity %d %v; encoded %d %v", plain.Code, plain.Header(), encoded.Code, encoded.Header())
	}
	z, err := gzip.NewReader(encoded.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	body, err := io.ReadAll(z)
	if err != nil || !bytes.Equal(body, plain.Body.Bytes()) || p.calls != 1 {
		t.Fatalf("encoded response diverged from shared snapshot: calls=%d err=%v", p.calls, err)
	}
	tag := encoded.Header().Get("ETag")
	if !strings.HasPrefix(tag, `W/"`) || plain.Header().Get("ETag") != tag {
		t.Fatalf("expected a shared weak validator: identity %q, gzip %q", plain.Header().Get("ETag"), tag)
	}
	unchanged := request("identity", tag)
	if unchanged.Code != 304 || unchanged.Header().Get("Vary") != "Accept-Encoding" || unchanged.Header().Get("ETag") != tag || p.calls != 1 {
		t.Fatalf("matching snapshot was rebuilt: %d %v calls=%d", unchanged.Code, unchanged.Header(), p.calls)
	}
	p.rows[0].PendingQuestion = false
	s.sessionSnapshots.invalidate()
	fresh := request("gzip", tag)
	if fresh.Code != 200 || fresh.Header().Get("ETag") == tag || p.calls != 2 {
		t.Fatalf("changed snapshot was not refreshed: %d %v calls=%d", fresh.Code, fresh.Header(), p.calls)
	}

	p.rows[1].Title = strings.Repeat("x", 2<<20)
	s.sessionSnapshots.invalidate()
	oversized := request("gzip", "")
	if oversized.Code != 200 || oversized.Header().Get("Content-Encoding") != "" || oversized.Body.Len() <= 2<<20 {
		t.Fatalf("oversized JSON should remain uncompressed: %d %v size=%d", oversized.Code, oversized.Header(), oversized.Body.Len())
	}
}

func TestSidebarAcceptsGzip(t *testing.T) {
	for _, tc := range []struct {
		name   string
		header []string
		want   bool
	}{
		{"absent", nil, false},
		{"different coding", []string{"br"}, false},
		{"explicit", []string{"deflate, GZIP"}, true},
		{"wildcard", []string{"br", "*;q=0.4"}, true},
		{"explicit exclusion", []string{"*", "gzip;q=0"}, false},
		{"invalid quality", []string{"gzip;q=invalid"}, false},
		{"above maximum", []string{"gzip;q=2"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := acceptsSnapshotGzip(tc.header); got != tc.want {
				t.Fatalf("accept %q = %v, want %v", tc.header, got, tc.want)
			}
		})
	}
}
