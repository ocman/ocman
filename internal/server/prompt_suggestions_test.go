package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/promptsuggest"
)

func TestPromptSuggestionsSettingReachesSupervisors(t *testing.T) {
	s := testServer(t)
	token := filepath.Join(t.TempDir(), "mcp-token")
	s.WithMCPTokenFile(token)
	path := promptsuggest.Path(filepath.Dir(token))
	handler := mustRoutes(t, s)
	request := func(method, body string) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/settings/prompt-suggestions", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", method, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	if body := request(http.MethodGet, ""); !strings.Contains(body, `"enabled":false`) {
		t.Fatalf("default = %s", body)
	}
	request(http.MethodPost, `{"enabled":true}`)
	if body := request(http.MethodGet, ""); !strings.Contains(body, `"enabled":true`) || !promptsuggest.Enabled(path) {
		t.Fatalf("saved = %s, published = %v", body, promptsuggest.Enabled(path))
	}
	// Startup repairs a copy that no longer matches the setting.
	if err := promptsuggest.Write(path, false); err != nil {
		t.Fatal(err)
	}
	if err := s.promptSuggestionsModule().Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !promptsuggest.Enabled(path) {
		t.Fatal("startup did not republish the setting")
	}
	s.WithMCPTokenFile("")
	request(http.MethodPost, `{"enabled":false}`)
}
