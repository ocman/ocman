package otelsettings

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/state/statetest"
)

func TestExportSetting(t *testing.T) {
	db := statetest.Open(t)
	m := &Module{Store: db}
	if m.Name() != "otel-settings" {
		t.Fatalf("unexpected module name: %s", m.Name())
	}
	mux := moduletest.Mount(m)
	for _, tc := range []struct {
		method, body string
		status       int
		allowed      bool
	}{
		{http.MethodGet, "", 200, true},
		{http.MethodPost, `{}`, 400, false},
		{http.MethodPost, `{"allowed":false}`, 200, false},
		{http.MethodGet, "", 200, false},
		{http.MethodPost, `{"allowed":true}`, 200, true},
	} {
		r := moduletest.Do(mux, tc.method, "/api/settings/otel-export", tc.body, "")
		if r.Code != tc.status {
			t.Fatalf("%s %s: got %d (%s), want %d", tc.method, tc.body, r.Code, r.Body.String(), tc.status)
		}
		if tc.status != http.StatusOK {
			continue
		}
		var result struct{ Allowed, Active *bool }
		if err := json.Unmarshal(r.Body.Bytes(), &result); err != nil || result.Allowed == nil || *result.Allowed != tc.allowed || result.Active == nil || *result.Active {
			t.Fatalf("unexpected preference response: %s, error: %v", r.Body.String(), err)
		}
	}
	mux = moduletest.Mount(&Module{})
	if r := moduletest.Do(mux, http.MethodGet, "/api/settings/otel-export", "", ""); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("no state database: got %d", r.Code)
	}
}
