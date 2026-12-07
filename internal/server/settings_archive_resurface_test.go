package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/state/statetest"
)

func TestArchiveResurfaceSettings(t *testing.T) {
	srv := &Server{stateDB: statetest.Open(t, ModuleSchemas()...)}
	for _, tc := range []struct {
		method, body, want string
		status             int
	}{
		{http.MethodGet, "", `"mode":"halt"`, 200},
		{http.MethodPost, `{"mode":"activity"}`, `"mode":"activity"`, 200},
		{http.MethodGet, "", `"mode":"activity"`, 200},
		{http.MethodPost, `{"mode":"halt"}`, `"mode":"halt"`, 200},
		{http.MethodPost, `{"mode":"unknown"}`, "", 400},
		{http.MethodPost, `{`, "", 400},
		{http.MethodDelete, "", "", 405},
	} {
		rec := httptest.NewRecorder()
		serveSetting(srv.archiveResurfaceSetting()).ServeHTTP(rec, httptest.NewRequest(tc.method, "/api/settings/archive-resurface", strings.NewReader(tc.body)))
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("%s %s: %d %s", tc.method, tc.body, rec.Code, rec.Body)
		}
	}
	rec := httptest.NewRecorder()
	serveSetting((&Server{}).archiveResurfaceSetting()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 503 {
		t.Fatalf("missing DB: %d", rec.Code)
	}
}
