package httpx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

func TestReadJSONRefusesOversizedBody(t *testing.T) {
	const limit = 8
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"at the limit", `{"n":12}`, http.StatusOK},
		{"over the limit", `{"n":123}`, http.StatusRequestEntityTooLarge},
		{"malformed", `{"n":`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			var v testSetting
			ok := ReadJSON(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body)), limit, &v)
			if rec.Code != tc.want || ok != (tc.want == http.StatusOK) {
				t.Fatalf("ok = %v, status = %d (%s), want %d", ok, rec.Code, rec.Body, tc.want)
			}
		})
	}
}

func TestWritePlatformErrorMessageTooLarge(t *testing.T) {
	rec := httptest.NewRecorder()
	WritePlatformError(rec, "sending message", platforms.ErrMessageTooLarge)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "too large") {
		t.Fatalf("got %d %q, want 413 naming the size", rec.Code, rec.Body)
	}
}
