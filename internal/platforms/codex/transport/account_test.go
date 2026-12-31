package codextransport

import (
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

func TestAccountPrefersRunningAdapter(t *testing.T) {
	for name, tc := range map[string]struct {
		quota   string
		used    float64
		budgets int
	}{
		"adapter reports quota":   {"1", 0.2, 1},
		"older adapter":           {"", 0.1, 0},
		"adapter fails to answer": {"error", 0.1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("FAKE_CODEX_ACP_QUOTA", tc.quota)
			r := newRig(t)
			p := r.platform(t.Context())
			check := func(used float64, budgets int) {
				t.Helper()
				account, err := p.Account(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if account.SubscriptionType != "plus" || len(account.RateLimits) != 1 || account.RateLimits[0].Name != "five_hour" ||
					account.RateLimits[0].Utilization != used || len(account.Budgets) != budgets {
					t.Fatalf("account = %+v", account)
				}
			}
			check(0.1, 0)
			if p.current() != nil {
				t.Fatal("reading usage launched a supervisor")
			}
			if _, err := p.CreateSession(t.Context(), platforms.CreateSessionRequest{Directory: "/repo"}); err != nil {
				t.Fatal(err)
			}
			check(tc.used, tc.budgets)
			r.killSupervisors()
			check(0.1, 0)
		})
	}
}
