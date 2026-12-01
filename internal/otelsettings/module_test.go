package otelsettings

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/module/moduletest"
	"github.com/ocman/ocman/internal/state"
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

func TestExportOptOutDoesNotChangeConfigOnDisk(t *testing.T) {
	path := statetest.Path(t)
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	config := []byte("version: 1\nsettings:\n  sharing_enabled: false\n")
	if err := os.WriteFile(configPath, config, 0600); err != nil {
		t.Fatal(err)
	}
	open := func() *state.DB {
		t.Helper()
		db, err := state.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		if err := db.EnableFileConfig(t.Context(), configPath); err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := open()
	res := moduletest.Do(moduletest.Mount(&Module{Store: db}), http.MethodPost, "/api/settings/otel-export", `{"allowed":false}`, "")
	if res.Code != http.StatusOK {
		t.Fatalf("save failed: %s", res.Body.String())
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(configPath); err != nil || string(got) != string(config) {
		t.Fatalf("save changed downgrade-compatible config: %q, err=%v", got, err)
	}
	if allowed, err := Allowed(t.Context(), open()); err != nil || allowed {
		t.Fatalf("reopened preference: allowed=%v, err=%v", allowed, err)
	}
}
