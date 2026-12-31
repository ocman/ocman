package codexprovider

import (
	"net/http"
	"testing"

	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestACPAccountReadsQuotaFromRunningAdapter(t *testing.T) {
	t.Setenv("FAKE_CODEX_ACP_QUOTA", "1")
	h, _ := acpHarness(t)
	if code := h.call("GET", "/account", nil, nil); code != http.StatusNotImplemented {
		t.Fatalf("without an adapter = %d", code)
	}
	createACP(t, h)
	var account providerprotocol.Account
	if code := h.call("GET", "/account", nil, &account); code != http.StatusOK {
		t.Fatalf("account = %d", code)
	}
	if len(account.RateLimits) != 1 || account.RateLimits[0].Name != "five_hour" || account.RateLimits[0].Utilization != 0.2 ||
		len(account.Budgets) != 1 || account.Budgets[0].RemainingUSD != 15 {
		t.Fatalf("account = %+v", account)
	}
}

func TestACPAccountUnsupportedByOlderAdapter(t *testing.T) {
	h, _ := acpHarness(t)
	createACP(t, h)
	if code := h.call("GET", "/account", nil, nil); code != http.StatusNotImplemented {
		t.Fatalf("account = %d", code)
	}
}
