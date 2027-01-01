package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/pluginsmod"
	"github.com/ocman/ocman/internal/remote"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/testutil"
	plugins "github.com/ocman/ocman/sdk/protocol"
)

type pluginManagementTest struct {
	s           *Server
	mux         *http.ServeMux
	cookie      *http.Cookie
	dir         string
	description plugins.Description
}

func newPluginManagementTest(t *testing.T) *pluginManagementTest {
	t.Helper()
	return newPluginManagementTestWithTimeout(t, 0)
}

func newPluginManagementTestWithTimeout(t *testing.T, readyTimeout time.Duration) *pluginManagementTest {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("OCMAN_PLUGIN_DIR", dir)
	db := statetest.Open(t, ModuleSchemas()...)
	s := &Server{stateDB: db, auth: newTestAuth(t, "password")}
	if readyTimeout > 0 {
		s.pluginsMod.set(pluginsmod.NewModule(pluginsmod.Deps{
			Store: db, ReadyTimeout: readyTimeout,
		}))
	}
	bindPlugins(s, context.Background())
	t.Cleanup(s.stopPluginProcesses)
	d := plugins.Description{ID: "org.example.management", Name: "Management", Version: "1", Protocol: plugins.Version{Major: 1}, Scope: plugins.ScopeOwner, MaxConcurrency: 1,
		Capabilities:    []plugins.Capability{plugins.ActionCapability},
		Actions:         []plugins.ActionDescriptor{{ID: "run", Label: "Run", Placement: "global", Surfaces: []string{"command-palette"}, RequiredGrants: []string{"context.owner"}}},
		RequestedGrants: []string{"context.owner"}, Settings: []plugins.Setting{
			{Key: "mode", Label: "Mode", Type: "string", Default: json.RawMessage(`"good"`), Enum: []string{"good", "bad", "hang"}},
			{Key: "token", Label: "Token", Type: "string", Secret: true, Required: true},
			{Key: "hosts", Label: "Hosts", Type: "string", List: true},
			{Key: "notes", Label: "Notes", Type: "string", Multiline: true},
		}}
	hello, _ := json.Marshal(plugins.Envelope{Type: plugins.TypeHello, Hello: &plugins.Hello{Mode: "$1", Token: "$OCMAN_PLUGIN_TOKEN", Description: &d}})
	script := "#!/bin/sh\nif [ \"$1\" = serve ]; then\nIFS= read -r config <&3\nprintf '%s\\n' \"$config\" >&2\ncase \"$config\" in *'\"bad\"'*) exit 1;; *'\"hang\"'*) /bin/sleep 10; exit 1;; esac\nfi\nIFS= read -r hello <<EOF\n" + string(hello) + "\nEOF\nprintf '%s\\n' \"$hello\"\nif [ \"$1\" = serve ]; then\nread -r ack\necho started >> starts\nread -r shutdown\nfi\n"
	testutil.WriteScript(t, filepath.Join(dir, "ocman-plugin-management"), script)
	mux, err := s.routes()
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.auth.issueCookie(w, httptest.NewRequest(http.MethodGet, "/", nil))
	return &pluginManagementTest{s, mux, w.Result().Cookies()[0], dir, d}
}

func (f *pluginManagementTest) request(method, path, body, peer, origin string, authenticated bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost:8228/api/plugins"+path, strings.NewReader(body))
	r.RemoteAddr = peer
	if authenticated {
		r.AddCookie(f.cookie)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	return w
}

func (f *pluginManagementTest) call(t *testing.T, method, path, body string, status int) string {
	t.Helper()
	w := f.request(method, path, body, "127.0.0.1:1234", "", true)
	if w.Code != status {
		t.Fatalf("%s %s: %d want %d: %s", method, path, w.Code, status, w.Body.String())
	}
	return w.Body.String()
}

func TestPluginProjectCatalogRequiresDirectoryAndLocalhost(t *testing.T) {
	f := newPluginManagementTest(t)
	if got := f.request(http.MethodPost, "/project-catalog", `{}`, "127.0.0.1:1234", "", true).Code; got != http.StatusBadRequest {
		t.Fatalf("missing directory: %d", got)
	}
	if got := f.request(http.MethodPost, "/project-catalog", `{"directory":"/repo"}`, "192.0.2.1:1234", "", true).Code; got != http.StatusForbidden {
		t.Fatalf("non-local request: %d", got)
	}
}

func (f *pluginManagementTest) approval(t *testing.T) string {
	t.Helper()
	p, err := f.s.stateDB.GetPlugin(t.Context(), f.description.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(remote.PluginInput{Approval: p.Approval, Grants: &p.Description.RequestedGrants})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPluginManagementGuards(t *testing.T) {
	f := newPluginManagementTest(t)
	base := "/" + f.description.ID
	for _, endpoint := range []struct{ method, path string }{
		{"GET", ""}, {"GET", "/discovery"}, {"GET", base + "/health"}, {"GET", base + "/configuration"}, {"GET", base + "/grants"}, {"GET", base + "/stderr"},
		{"GET", "/updates"}, {"POST", "/updates"}, {"GET", "/install"}, {"POST", "/install"}, {"POST", "/install/preview"}, {"POST", base + "/uninstall"},
		{"POST", "/rescan"}, {"POST", base + "/enable"}, {"POST", base + "/disable"}, {"POST", base + "/install-new"}, {"POST", base + "/grants"},
		{"POST", base + "/configuration/validate"}, {"POST", base + "/configuration"}, {"POST", base + "/restart"}, {"POST", base + "/retry"}, {"POST", base + "/remove-data"},
	} {
		t.Run(endpoint.method+endpoint.path, func(t *testing.T) {
			if w := f.request(endpoint.method, endpoint.path, "{}", "127.0.0.1:1", "", false); w.Code != 401 {
				t.Fatalf("auth: %d", w.Code)
			}
			if w := f.request("DELETE", endpoint.path, "{}", "127.0.0.1:1", "", true); w.Code != 405 {
				t.Fatalf("method: %d", w.Code)
			}
			if endpoint.method == "POST" || strings.HasSuffix(endpoint.path, "/stderr") || endpoint.path == "/install" {
				for _, source := range []struct{ peer, origin string }{{"192.0.2.1:1", ""}, {"127.0.0.1:1", "https://evil.example"}} {
					if w := f.request(endpoint.method, endpoint.path, "{}", source.peer, source.origin, true); w.Code != 403 {
						t.Fatalf("origin/peer: %d", w.Code)
					}
				}
			}
		})
	}
}

func TestPluginEnableRequiresReviewedRegistration(t *testing.T) {
	f := newPluginManagementTest(t)
	base := "/" + f.description.ID
	f.call(t, "POST", "/rescan", `{}`, 200)
	f.call(t, "POST", base+"/configuration", `{"secrets":{"token":"working"}}`, 200)
	f.call(t, "POST", base+"/enable", `{"grants":["context.owner"]}`, 409)
	approved := f.approval(t)
	p, err := f.s.stateDB.GetPlugin(t.Context(), f.description.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"checksum", "description", "path"} {
		switch change {
		case "checksum":
			p.Checksum = strings.Repeat("a", 64)
		case "description":
			p.Description.Name = "Changed without new grants"
		case "path":
			p.ExecutablePath += "-replacement"
		}
		if err := f.s.stateDB.DiscoverPlugin(t.Context(), p.Description, p.ExecutablePath, p.Checksum, nil); err != nil {
			t.Fatal(err)
		}
		f.call(t, "POST", base+"/enable", approved, 409)
		approved = f.approval(t)
	}
	p, err = f.s.stateDB.GetPlugin(t.Context(), f.description.ID)
	if err != nil || p.Enabled || f.s.pluginsModule().Running() != 0 {
		t.Fatalf("stale approval enabled replacement: %+v %v", p, err)
	}
}

func TestPluginRejectedDiscoveryDiagnostics(t *testing.T) {
	f := newPluginManagementTest(t)
	testutil.WriteScript(t, filepath.Join(f.dir, "ocman-plugin-broken"), "#!/bin/sh\necho malformed-private-output\n")
	f.call(t, "POST", "/rescan", `{}`, 200)
	body := f.call(t, "GET", "/discovery", "", 200)
	if !strings.Contains(body, "ocman-plugin-broken") || !strings.Contains(body, plugins.ErrInvalidMessage.Error()) || strings.Contains(body, "private-output") {
		t.Fatalf("missing or unsafe discovery diagnostic: %s", body)
	}
	if err := os.Remove(filepath.Join(f.dir, "ocman-plugin-broken")); err != nil {
		t.Fatal(err)
	}
	f.call(t, "POST", "/rescan", `{}`, 200)
	if body := f.call(t, "GET", "/discovery", "", 200); strings.TrimSpace(body) != "[]" {
		t.Fatalf("stale discovery diagnostic: %s", body)
	}
}

func TestPluginStartupRecoversInterruptedConfiguration(t *testing.T) {
	f := newPluginManagementTest(t)
	base := "/" + f.description.ID
	f.call(t, "POST", "/rescan", `{}`, 200)
	f.call(t, "POST", base+"/configuration", `{"secrets":{"token":"working"}}`, 200)
	f.call(t, "POST", base+"/enable", f.approval(t), 200)
	f.s.stopPluginProcesses()
	// Reproduce a host exit after persisting the candidate but before readiness.
	if err := f.s.stateDB.SetPluginConfiguration(t.Context(), f.description.ID, map[string]json.RawMessage{"mode": json.RawMessage(`"bad"`)}, map[string]string{"token": "candidate"}); err != nil {
		t.Fatal(err)
	}
	restarted := bindPlugins(&Server{stateDB: f.s.stateDB}, context.Background())
	t.Cleanup(restarted.stopPluginProcesses)
	if _, err := restarted.pluginsModule().RescanPlugins(t.Context()); err != nil {
		t.Fatal(err)
	}
	p, err := f.s.stateDB.GetPlugin(t.Context(), f.description.ID)
	if err != nil || string(p.Configuration.Values["mode"]) != `"good"` {
		t.Fatalf("unverified configuration survived restart: %+v %v", p.Configuration, err)
	}
	if err := f.s.stateDB.WithPluginSecrets(t.Context(), f.description.ID, func(secrets map[string]string) error {
		if secrets["token"] != "working" {
			t.Error("unverified secret survived restart")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPluginManagementLifecycle(t *testing.T) {
	f := newPluginManagementTest(t)
	base := "/" + f.description.ID
	f.call(t, "POST", "/rescan", "{}", 200)
	f.call(t, "POST", base+"/enable", `{}`, 400)
	f.call(t, "POST", base+"/enable", `{"grants":[]}`, 400)
	f.call(t, "POST", base+"/enable", f.approval(t), 400) // Required config missing.
	f.call(t, "POST", base+"/configuration/validate", `{"values":{"token":"wrong-channel"}}`, 400)
	f.call(t, "POST", base+"/configuration", `{"values":{"mode":"good"},"secrets":{"token":"first-secret"}}`, 200)
	// A removed schema field may still have a retained secret snapshot. Never
	// pass that undeclared secret to the current executable.
	if err := f.s.stateDB.SetPluginConfiguration(t.Context(), f.description.ID, map[string]json.RawMessage{"mode": json.RawMessage(`"good"`)}, map[string]string{"obsolete": "obsolete-secret"}); err != nil {
		t.Fatal(err)
	}
	f.call(t, "POST", base+"/enable", f.approval(t), 200)
	first := f.s.pluginsModule().Process(f.description.ID)
	if first == nil || first.Health().Status != "ready" {
		t.Fatal("not ready")
	}
	if strings.Contains(first.RedactedStderr(func(text string) string { return text }), "obsolete") {
		t.Fatal("undeclared secret delivered")
	}
	list := "/actions?placement=global&surface=command-palette"
	if body := f.call(t, "GET", list, "", 200); !strings.Contains(body, `"id":"run"`) {
		t.Fatal(body)
	}
	for _, path := range []string{"", base + "/health", base + "/configuration", base + "/stderr"} {
		body := f.call(t, "GET", path, "", 200)
		if strings.Contains(body, "first-secret") {
			t.Fatalf("secret leaked on %s: %s", path, body)
		}
	}
	if body := f.call(t, "GET", base+"/stderr", "", 200); !strings.Contains(body, "[REDACTED]") {
		t.Fatal(body)
	}
	f.call(t, "POST", base+"/configuration", `{"values":{"mode":"bad"},"secrets":{"token":"failed-secret"}}`, 503)
	p, err := f.s.stateDB.GetPlugin(t.Context(), f.description.ID)
	if err != nil || string(p.Configuration.Values["mode"]) != `"good"` || p.Health.Status != "ready" {
		t.Fatalf("rollback: %+v %v", p, err)
	}
	if err := f.s.stateDB.WithPluginSecrets(t.Context(), f.description.ID, func(secrets map[string]string) error {
		if secrets["token"] != "first-secret" {
			t.Error("secret not rolled back")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.call(t, "POST", base+"/configuration", `{"values":{"mode":"good","hosts":["a","b"],"notes":"one\ntwo"},"secrets":{"token":"next-secret"}}`, 200)
	if body := f.call(t, "GET", base+"/stderr", "", 200); !strings.Contains(body, `\"hosts\":[\"a\",\"b\"]`) || !strings.Contains(body, `\"notes\":\"one\\ntwo\"`) {
		t.Fatalf("list or multiline not delivered on fd 3: %s", body)
	}
	if body := f.call(t, "GET", base+"/configuration", "", 200); !strings.Contains(body, `"hosts":["a","b"]`) || !strings.Contains(body, `"notes":"one\ntwo"`) {
		t.Fatalf("list or multiline not read back: %s", body)
	}
	f.call(t, "POST", base+"/restart", `{}`, 200)
	f.call(t, "POST", base+"/retry", `{}`, 200)
	f.call(t, "POST", base+"/grants", `{"grants":[]}`, 200)
	if body := f.call(t, "GET", list, "", 200); strings.TrimSpace(body) != "[]" {
		t.Fatalf("revoked action: %s", body)
	}
	p, _ = f.s.stateDB.GetPlugin(t.Context(), f.description.ID)
	if len(p.Grants) != 0 {
		t.Fatal("grants not revoked")
	}
	f.call(t, "POST", base+"/remove-data", `{}`, 409)
	dataDir, err := f.s.stateDB.PluginDataDir(t.Context(), f.description.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.call(t, "POST", base+"/disable", `{}`, 200)
	p, _ = f.s.stateDB.GetPlugin(t.Context(), f.description.ID)
	if p.Enabled || !p.Configuration.Secrets["token"] || f.s.pluginsModule().Running() != 0 {
		t.Fatalf("disable: %+v", p)
	}
	if body := f.call(t, "GET", base+"/stderr", "", 200); !strings.Contains(body, "[REDACTED]") || strings.Contains(body, "next-secret") {
		t.Fatal(body)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "starts")); err != nil {
		t.Fatal(err)
	}
	f.call(t, "POST", base+"/restart", `{}`, 409)
	f.call(t, "POST", base+"/remove-data", `{}`, 200)
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("data retained: %v", err)
	}
	f.call(t, "GET", base+"/health", "", 404)
}

func TestPluginManagementValidation(t *testing.T) {
	f := newPluginManagementTest(t)
	base := "/" + f.description.ID
	f.call(t, "POST", "/rescan", "{}", 200)
	for _, input := range []string{
		`{`, `{}`, `null`, `{} {}`, `{"unknown":true}`, `{"values":{"mode":null}}`, `{"values":{"mode":"no"}}`,
		`{"values":{"undeclared":"value"}}`, `{"secrets":{"undeclared":"value"}}`, `{"secrets":{"mode":"wrong-channel"}}`,
		`{"secrets":{"token":""}}`, `{"secrets":{"token":true}}`, `{"values":{"hosts":"a"}}`, `{"values":{"hosts":[1]}}`,
		`{"secrets":{"token":"` + strings.Repeat("x", plugins.MaxMessageBytes) + `"}}`,
	} {
		f.call(t, "POST", base+"/configuration/validate", input, 400)
	}
	f.call(t, "POST", base+"/configuration/validate", `{"secrets":{"token":"validation-only"}}`, 200)
	p, _ := f.s.stateDB.GetPlugin(t.Context(), f.description.ID)
	if p.Configuration.Secrets["token"] {
		t.Fatal("validation wrote secret")
	}
	f.call(t, "POST", base+"/configuration", `{"secrets":{"token":"retained"}}`, 200)
	f.call(t, "POST", base+"/configuration/validate", `{"values":{}}`, 200)
	f.call(t, "GET", base+"/configuration", "", 200)
	f.call(t, "GET", base+"/grants", "", 200)
	for _, grants := range []string{`{}`, `{"grants":null}`, `{"grants":["unknown"]}`, `{"grants":["context.owner","context.owner"]}`} {
		f.call(t, "POST", base+"/grants", grants, 400)
		f.call(t, "POST", base+"/enable", grants, 400)
	}
	f.call(t, "POST", base+"/grants", `{"grants":[]}`, 200)
	f.call(t, "GET", base+"/unknown", "", 404)
	f.call(t, "GET", "/unknown", "", 404)
	f.call(t, "POST", "/missing/disable", `{}`, 404)
	f.call(t, "POST", "/org.example.missing/remove-data", `{}`, 200)
	f.call(t, "POST", "/missing/remove-data", `{}`, 400)
	if err := f.s.stateDB.RemovePlugin(t.Context(), f.description.ID); err != nil {
		t.Fatal(err)
	}
	f.call(t, "POST", base+"/enable", `{"grants":["context.owner"]}`, 409)
}

func TestPluginManagementFailedLaunchAndRetry(t *testing.T) {
	f := newPluginManagementTest(t)
	base := "/" + f.description.ID
	f.call(t, "POST", "/rescan", `{}`, 200)
	f.call(t, "POST", base+"/configuration", `{"values":{"mode":"bad"},"secrets":{"token":"failed-secret"}}`, 200)
	f.call(t, "POST", base+"/enable", f.approval(t), 503)
	if body := f.call(t, "GET", base+"/health", "", 200); !strings.Contains(body, "unhealthy") {
		t.Fatal(body)
	}
	if body := f.call(t, "GET", base+"/stderr", "", 200); !strings.Contains(body, "[REDACTED]") || strings.Contains(body, "failed-secret") {
		t.Fatal(body)
	}
	f.call(t, "POST", base+"/configuration", `{"values":{"mode":"good"}}`, 409)
	f.call(t, "POST", base+"/disable", `{}`, 200)
	f.call(t, "POST", base+"/configuration", `{"values":{"mode":"good"}}`, 200)
	f.call(t, "POST", base+"/enable", f.approval(t), 200)
	f.s.pluginsModule().Process(f.description.ID).Stop()
	if err := f.s.stateDB.SetPluginHealth(t.Context(), f.description.ID, state.PluginHealth{Status: "unhealthy", RestartCount: 5}); err != nil {
		t.Fatal(err)
	}
	f.call(t, "POST", base+"/retry", `{}`, 200)
	if body := f.call(t, "GET", base+"/health", "", 200); !strings.Contains(body, `"status":"ready"`) || !strings.Contains(body, `"restartCount":0`) {
		t.Fatal(body)
	}
}

func TestPluginConfigurationCancellationRollsBack(t *testing.T) {
	f := newPluginManagementTest(t)
	base := "/" + f.description.ID
	f.call(t, "POST", "/rescan", `{}`, 200)
	f.call(t, "POST", base+"/configuration", `{"secrets":{"token":"working"}}`, 200)
	f.call(t, "POST", base+"/enable", f.approval(t), 200)
	// The deadline must land while the plugin hangs (10s), not during the
	// state writes before it: a loaded CI runner took >150ms to get there,
	// and an earlier expiry surfaces as a 500 from the state layer.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	r := httptest.NewRequest(http.MethodPost, "http://localhost:8228/api/plugins"+base+"/configuration", strings.NewReader(`{"values":{"mode":"hang"},"secrets":{"token":"candidate"}}`)).WithContext(ctx)
	r.RemoteAddr = "127.0.0.1:1234"
	r.AddCookie(f.cookie)
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatalf("cancel: %d %s", w.Code, w.Body.String())
	}
	p, err := f.s.stateDB.GetPlugin(t.Context(), f.description.ID)
	if err != nil || p.Health.Status != "ready" || string(p.Configuration.Values["mode"]) != `"good"` {
		t.Fatalf("rollback: %+v %v", p, err)
	}
}

func TestPluginManagementUnavailable(t *testing.T) {
	f := newPluginManagementTest(t)
	// The same routes on a server without a state DB.
	none := &pluginManagementTest{s: &Server{auth: f.s.auth}, cookie: f.cookie}
	var err error
	if none.mux, err = none.s.routes(); err != nil {
		t.Fatal(err)
	}
	none.call(t, "GET", "", "", 503)
	none.call(t, "POST", "/rescan", `{}`, 503)
	none.call(t, "GET", "/org.example.management/health", "", 503)
	f.call(t, "POST", "/rescan", `{}`, 200)
	f.call(t, "POST", "/org.example.management/configuration", `{"secrets":{"token":"secret"}}`, 200)
	f.s.stopPluginProcesses()
	f.call(t, "POST", "/org.example.management/enable", f.approval(t), 503)
	if err := f.s.stateDB.Close(); err != nil {
		t.Fatal(err)
	}
	f.call(t, "GET", "", "", 500)
	f.call(t, "POST", "/rescan", `{}`, 500)
	f.call(t, "GET", "/org.example.management/health", "", 500)
}

func TestPluginManagementConflicts(t *testing.T) {
	f := newPluginManagementTest(t)
	base := "/" + f.description.ID
	f.call(t, "POST", "/rescan", "{}", 200)
	writeDiscoveryPlugin(t, f.dir, "ocman-plugin-duplicate", f.description.ID, "1")
	f.call(t, "POST", "/rescan", "{}", 200)
	if body := f.call(t, "GET", base+"/health", "", 200); !strings.Contains(body, "conflict") {
		t.Fatal(body)
	}
	for _, action := range []string{"enable", "restart", "retry"} {
		f.call(t, "POST", base+"/"+action, `{"grants":["context.owner"]}`, 409)
	}
	f.call(t, "POST", base+"/disable", `{}`, 200)
	if body := f.call(t, "GET", base+"/health", "", 200); !strings.Contains(body, "conflict") {
		t.Fatal(body)
	}
	if f.s.pluginsModule().Running() != 0 {
		t.Fatal("conflicted plugin launched")
	}
}
