package httpx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteConditionalJSON(t *testing.T) {
	read := func(value any, tags ...string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/inbox", nil)
		for _, tag := range tags {
			r.Header.Add("If-None-Match", tag)
		}
		w := httptest.NewRecorder()
		WriteConditionalJSON(w, r, value)
		return w
	}
	first := strings.Repeat("a", 200)
	second := strings.Repeat("b", 200)
	initial := read(first)
	tag := initial.Header().Get("ETag")
	if initial.Code != 200 || initial.Body.String() != `"`+first+`"` || tag == "" || initial.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("initial: %v", initial.Result())
	}
	if w := read(first, `"stale"`, `"also-stale", W/`+tag); w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("ETag") != tag {
		t.Fatalf("same representation: %d %q", w.Code, w.Body)
	}
	if w := read(second, tag); w.Code != 200 || w.Body.String() != `"`+second+`"` || w.Header().Get("ETag") == tag {
		t.Fatalf("changed representation: %d %q", w.Code, w.Body)
	}
	if w := read([]int{1}, tag); w.Code != 200 || w.Body.String() != "[1]" || w.Header().Get("ETag") != "" {
		t.Fatalf("small representation: %d %q", w.Code, w.Body)
	}
	if w := read(make(chan int), "*"); w.Code != 500 || w.Header().Get("ETag") != "" {
		t.Fatalf("encode failure: %d %q", w.Code, w.Body)
	}
}
