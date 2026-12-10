package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platformconnections"
	ocv2 "github.com/ocman/ocman/internal/platforms/opencode/apiv2"
	"github.com/ocman/ocman/internal/state/statetest"
)

func passwordServer(t *testing.T, password string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, got, ok := r.BasicAuth(); !ok || got != password {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/api/info" {
			http.NotFound(w, r) // answer as a plain server, without v2 translation
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func registerService(t *testing.T, url, password string) {
	t.Helper()
	record, err := json.Marshal(map[string]any{"url": url, "pid": os.Getpid(), "version": "2.2.7"})
	if err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string][]byte{ocv2.ServiceStatePath(): record, ocv2.ServiceConfigPath(): []byte(`{"password":"` + password + `"}`)} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// OpenCode's background service can register after ocman generated its own
// password. Ocman must authenticate to that service with the service's
// password, while its own server keeps ocman's.
func TestLegacyConnectionAuthenticatesToLaterService(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	core := statetest.Open(t, platformconnections.Schema)
	store := platformconnections.New(core)
	if _, err := store.Initialize(t.Context(), platformconnections.Seed{ExistingInstallation: true, Connections: []platformconnections.Input{{Kind: "opencode", Name: "Original", Configuration: "existing", Directory: t.TempDir(), Enabled: true}}}); err != nil {
		t.Fatal(err)
	}
	c, err := store.Legacy(t.Context(), "opencode")
	if err != nil {
		t.Fatal(err)
	}
	factory := connectionFactory{state: core, openCodeDB: db.DefaultDBPath()}
	auth, err := factory.connectionAuth(t.Context(), c)
	if err != nil || !auth.Enabled() {
		t.Fatalf("auth=%v err=%v; want ocman's generated password", auth, err)
	}
	own, err := startupOpenCodePassword(t.Context(), core, "", true, true)
	if err != nil {
		t.Fatal(err)
	}
	ownServer := passwordServer(t, own)
	service := passwordServer(t, "late-service-password")
	registerService(t, service.URL, "late-service-password")

	client := &http.Client{Transport: auth.Transport(nil)}
	for name, url := range map[string]string{"service": service.URL, "own server": ownServer.URL} {
		resp, err := client.Get(url + "/config")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: HTTP %d", name, resp.StatusCode)
		}
	}
}
