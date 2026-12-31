package acpbackend

import (
	"net/http"
	"testing"

	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestAccountReadsQuotaFromRunningAgent(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	t.Setenv("OCMAN_FAKE_AGY_QUOTA", "1")
	b, stop := testBackend(t, opts)
	defer stop()
	var hello providerprotocol.Hello
	call(t, b, http.MethodGet, "/hello", "", http.StatusOK, &hello)
	if !hello.Capabilities.Account {
		t.Fatal("account capability missing")
	}
	call(t, b, http.MethodGet, "/account", "", http.StatusNotImplemented, nil)
	call(t, b, http.MethodPost, "/sessions", `{}`, http.StatusOK, nil)
	var account providerprotocol.Account
	call(t, b, http.MethodGet, "/account", "", http.StatusOK, &account)
	if len(account.RateLimits) != 1 || account.RateLimits[0].Name != "weekly" || account.RateLimits[0].Utilization != 0.3 {
		t.Fatalf("account = %+v", account)
	}
}

func TestAccountUnsupportedByAgent(t *testing.T) {
	opts := testOptions(t)
	installFakeAgent(t, opts)
	b, stop := testBackend(t, opts)
	defer stop()
	call(t, b, http.MethodPost, "/sessions", `{}`, http.StatusOK, nil)
	call(t, b, http.MethodGet, "/account", "", http.StatusNotImplemented, nil)
}
