package ocapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	ocv2 "github.com/ocman/ocman/internal/platforms/opencode/apiv2"
)

func passwordEcho(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, password, _ := r.BasicAuth()
		w.Header().Set("X-Password", password)
		if r.URL.Path == "/api/info" {
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func sentPassword(t *testing.T, auth Auth, endpoint string) string {
	t.Helper()
	resp, err := (&http.Client{Transport: auth.Transport(nil)}).Get(endpoint + "/config")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.Header.Get("X-Password")
}

func TestServicePasswordIsScopedToTheServiceEndpoint(t *testing.T) {
	service, own := passwordEcho(t), passwordEcho(t)
	serviceHost := mustHost(t, service.URL)
	lookups := 0
	registered := true
	auth := New("ocman").withServiceLookup(func() (string, string, bool) {
		lookups++
		return serviceHost, "service", registered
	})
	if got := sentPassword(t, auth, service.URL); got != "service" {
		t.Fatalf("service got %q; want the service password", got)
	}
	if got := sentPassword(t, auth, own.URL); got != "ocman" {
		t.Fatalf("own server got %q; want ocman's password", got)
	}
	if lookups != 1 {
		t.Fatalf("lookups = %d; want the registration cached", lookups)
	}
	if auth == New("ocman") || !auth.Enabled() {
		t.Fatal("service-scoped auth lost its identity or ocman's password")
	}

	old := serviceLookupTTL
	serviceLookupTTL = 0
	t.Cleanup(func() { serviceLookupTTL = old })
	registered = false
	if got := sentPassword(t, auth, service.URL); got != "ocman" {
		t.Fatalf("unregistered service got %q; want ocman's password", got)
	}
}

func TestStaticAuthIgnoresRegisteredService(t *testing.T) {
	service := passwordEcho(t)
	if got := sentPassword(t, New("explicit"), service.URL); got != "explicit" {
		t.Fatalf("got %q; want the configured password", got)
	}
}

func TestRegisteredServiceLookup(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, _, ok := registeredService(); ok {
		t.Fatal("no registration resolved a service")
	}
	record := fmt.Sprintf(`{"url":"http://127.0.0.1:49374","pid":%d,"version":"2.2.7"}`, os.Getpid())
	writeFile(t, ocv2.ServiceStatePath(), record)
	if _, _, ok := registeredService(); ok {
		t.Fatal("service without a password resolved credentials")
	}
	writeFile(t, ocv2.ServiceConfigPath(), `{"password":"service"}`)
	if host, password, ok := registeredService(); !ok || host != "127.0.0.1:49374" || password != "service" {
		t.Fatalf("host=%q ok=%v; want the registered service and its password", host, ok)
	}
	writeFile(t, ocv2.ServiceConfigPath(), `not json`)
	if _, _, ok := registeredService(); ok {
		t.Fatal("unreadable service config resolved credentials")
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustHost(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Host
}
