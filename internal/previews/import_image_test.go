package previews

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/module/moduletest"
)

func TestImportImageFrame(t *testing.T) {
	mux := moduletest.Mount(&Module{})
	const origin = "https://images.example:8443"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/previews/import-image?origin="+url.QueryEscape(origin), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d, body=%s", w.Code, w.Body.String())
	}
	_, script, ok := strings.Cut(w.Body.String(), "<script>")
	if !ok || !strings.HasSuffix(script, "</script>") || strings.Contains(script[:len(script)-len("</script>")], "</script>") {
		t.Fatal("expected one inline script")
	}
	hash := sha256.Sum256([]byte(strings.TrimSuffix(script, "</script>")))
	fixture, err := os.ReadFile("../../frontend/e2e/browser-security/headers.json")
	if err != nil {
		t.Fatal(err)
	}
	var headers map[string]string
	if err := json.Unmarshal(fixture, &headers); err != nil {
		t.Fatal(err)
	}
	policy := strings.NewReplacer("{{origin}}", origin, "{{hash}}", base64.StdEncoding.EncodeToString(hash[:])).Replace(headers["importImage"])
	for name, want := range map[string]string{
		"Content-Security-Policy": policy, "Content-Type": "text/html; charset=utf-8", "X-Content-Type-Options": "nosniff",
		"X-Frame-Options": "SAMEORIGIN", "Referrer-Policy": "no-referrer", "Cache-Control": "no-store",
	} {
		if got := w.Header().Get(name); got != want {
			t.Errorf("%s=%q, want %q", name, got, want)
		}
	}
}

func TestImportImageFrameRejectsUnsafeOriginsAndRequiresAuth(t *testing.T) {
	mux := moduletest.Mount(&Module{})
	for _, origin := range []string{"", "file:///tmp/img.png", "https://images.example/path", "https://images.example?secret=test", "https://user@images.example", "https://images.example;connect-src*"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/previews/import-image?origin="+url.QueryEscape(origin), nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("origin %q: status %d", origin, w.Code)
		}
	}
	router := moduletest.Router{Mux: http.NewServeMux(), Auth: func(http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }
	}}
	(&Module{}).Routes(router)
	w := httptest.NewRecorder()
	router.Mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/previews/import-image?origin=https://images.example", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("frame bypassed auth: %d", w.Code)
	}
}
