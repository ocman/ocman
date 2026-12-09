package platformsettings

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

type router struct {
	module.Router
	path    string
	handler http.HandlerFunc
}

func (r *router) LocalSetting(path string, handler http.HandlerFunc) {
	if path == "/api/settings/platforms" {
		r.path, r.handler = path, handler
	}
}

func TestSettings(t *testing.T) {
	path := statetest.Path(t)
	store, err := state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	m := New(store)
	r := &router{}
	m.Routes(r)
	if m.Name() != "platform-settings" || r.path != "/api/settings/platforms" {
		t.Fatalf("route: %+v", r)
	}
	request := func(method, body string, status int, contains string) {
		t.Helper()
		w := httptest.NewRecorder()
		r.handler(w, httptest.NewRequest(method, r.path, strings.NewReader(body)))
		if w.Code != status || !strings.Contains(w.Body.String(), contains) {
			t.Fatalf("%s %s: %d %s", method, body, w.Code, w.Body.String())
		}
	}
	request("GET", "", 200, `"enabled":["opencode","claudecode"]`)
	request("GET", "", 200, `"platforms":[{"id":"opencode","label":"OpenCode"},{"id":"claudecode","label":"Claude Code"},{"id":"codex","label":"Codex","setup":true},{"id":"antigravity","label":"Antigravity","setup":true}]`)
	request("POST", `{"enabled":["antigravity"]}`, 200, `"enabled":["antigravity"]`)
	for _, body := range []string{`{}`, `{"enabled":[]}`, `{"enabled":["unknown"]}`, `{"enabled":["opencode","opencode"]}`, `invalid`} {
		request("POST", body, 400, "")
	}
	request("PUT", "", 405, "")
	request("POST", `{"enabled":["opencode","codex"]}`, 200, `"enabled":["codex","opencode"]`)
	request("POST", `{"enabled":["claudecode"]}`, 200, `"enabled":["claudecode"]`)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m.store = store
	request("GET", "", 200, `"enabled":["claudecode"]`)
	selected, err := Resolve(t.Context(), store, Default, false)
	if err != nil || selected != "claudecode" {
		t.Fatalf("saved startup: %q %v", selected, err)
	}
	selected, err = Resolve(t.Context(), store, "opencode", true)
	if err != nil || selected != "opencode" {
		t.Fatalf("CLI override: %q %v", selected, err)
	}
	selected, err = Resolve(t.Context(), store, "opencode,antigravity", true)
	if err != nil || selected != "opencode,antigravity" {
		t.Fatalf("Antigravity CLI override: %q %v", selected, err)
	}
	if err := store.SetSetting(t.Context(), setting, "unknown"); err != nil {
		t.Fatal(err)
	}
	request("GET", "", 500, "")
	if _, err := Resolve(t.Context(), store, Default, false); err == nil {
		t.Fatal("invalid saved selection accepted")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	request("GET", "", 500, "")
	request("POST", `{"enabled":["opencode"]}`, 500, "")
	m.store = nil
	request("GET", "", 503, "unavailable")
}

func TestSettingsRejectsSaveWhenNamedConnectionsAuthoritative(t *testing.T) {
	store := statetest.Open(t)
	named := true
	m := New(store).WithNamedConnections(func() bool { return named })
	m.Configure(func() {}, []string{"opencode", "claudecode"}, false, nil)
	r := &router{}
	m.Routes(r)
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.handler(w, httptest.NewRequest(http.MethodPost, r.path, strings.NewReader(body)))
		return w
	}
	for _, id := range []string{"opencode", "claudecode", "codex", "antigravity"} {
		if w := post(`{"enabled":["` + id + `"]}`); w.Code != 409 || !strings.Contains(w.Body.String(), "Platform connections") {
			t.Fatalf("%s: %d %s", id, w.Code, w.Body.String())
		}
	}
	if _, saved, err := store.GetSetting(t.Context(), setting); err != nil || saved || m.pending {
		t.Fatalf("named save wrote %v pending=%v %v", saved, m.pending, err)
	}
	named = false
	if w := post(`{"enabled":["codex"]}`); w.Code != 200 || !m.pending {
		t.Fatalf("legacy save: %d %s", w.Code, w.Body.String())
	}
}
