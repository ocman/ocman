package acpexec

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestQuotaCapability(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"agentCapabilities":{"quota":{}}}`:   true,
		`{"agentCapabilities":{"quota":null}}`: false,
		`{"agentCapabilities":{}}`:             false,
		`{"quota":{}}`:                         false,
		`{broken`:                              false,
	} {
		if got := advertisesQuota(json.RawMessage(raw)); got != want {
			t.Errorf("%s = %v", raw, got)
		}
	}
}

func TestClientAccount(t *testing.T) {
	got, err := startTestClient(t, "quota", Handlers{}).Account(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	want := []providerprotocol.RateLimit{{Name: "five_hour", Utilization: 0.42,
		ResetsAt: time.Date(2026, 10, 6, 18, 0, 0, 0, time.UTC).UnixMilli()}}
	if !reflect.DeepEqual(got.RateLimits, want) {
		t.Fatalf("limits = %+v", got.RateLimits)
	}
	if _, err := startTestClient(t, "quota-signed-out", Handlers{}).Account(testContext(t)); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("signed out = %v", err)
	}
	_, err = startTestClient(t, "quota-error", Handlers{}).Account(testContext(t))
	if err == nil || errors.Is(err, platforms.ErrNotFound) || errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("failed read = %v", err)
	}
	// The peer ends on any quota/status it did not advertise.
	c := startTestClient(t, "normal", Handlers{})
	if _, err := c.Account(testContext(t)); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("without capability = %v", err)
	}
}

func TestQuotaReader(t *testing.T) {
	var r QuotaReader
	plain := startTestClient(t, "normal", Handlers{})
	for _, clients := range [][]*Client{nil, {nil, plain}} {
		if _, err := r.Read(testContext(t), clients); !errors.Is(err, platforms.ErrUnsupported) {
			t.Fatalf("no quota agent = %v", err)
		}
	}
	quota := startTestClient(t, "quota", Handlers{})
	if got, err := r.Read(testContext(t), []*Client{plain, quota}); err != nil || len(got.RateLimits) != 1 {
		t.Fatalf("read = %+v, %v", got, err)
	}
	_ = quota.Close()
	<-quota.Done()
	// Unsupported would hide the account; the last reading must stay instead.
	for _, clients := range [][]*Client{nil, {quota}} {
		if _, err := r.Read(testContext(t), clients); err == nil || errors.Is(err, platforms.ErrUnsupported) {
			t.Fatalf("agent stopped = %v", err)
		}
	}
}

func TestQuotaAccountMapping(t *testing.T) {
	reset := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		pools   string
		limits  []providerprotocol.RateLimit
		budgets []platforms.ProviderBudget
	}{
		"empty": {pools: `[]`},
		"known windows once, then labels": {
			pools: `[{"poolId":"plan","label":"Plan","meters":[
				{"meterId":"w","window":"P7D","usedPercent":10},
				{"meterId":"o","label":"Opus","window":"P7D","usedPercent":20},
				{"meterId":"o2","label":"Opus","window":"P1W","usedPercent":30}]},
				{"poolId":"other","meters":[{"meterId":"h","window":"PT5H","usedPercent":40},{"meterId":"m","window":"P1M","usedPercent":50}]}]`,
			limits: []providerprotocol.RateLimit{{Name: "weekly", Utilization: .1}, {Name: "7 days · Plan Opus", Utilization: .2},
				{Name: "7 days · plan/o2", Utilization: .3}, {Name: "five_hour", Utilization: .4}, {Name: "Monthly · other m", Utilization: .5}},
		},
		// Settings reads the period for the pace from the label.
		"labels carry the period": {
			pools: `[{"poolId":"p","meters":[
				{"meterId":"a","window":"PT1H","usedPercent":10},{"meterId":"b","window":"PT30M","usedPercent":10},
				{"meterId":"c","window":"P30D","usedPercent":10},{"meterId":"d","window":"P2W","usedPercent":10},
				{"meterId":"e","window":"P0D","usedPercent":10},{"meterId":"f","window":"rolling","usedPercent":10}]}]`,
			limits: []providerprotocol.RateLimit{{Name: "1 hour · p a", Utilization: .1}, {Name: "30 minutes · p b", Utilization: .1},
				{Name: "30 days · p c", Utilization: .1}, {Name: "14 days · p d", Utilization: .1}, {Name: "p e", Utilization: .1}, {Name: "p f", Utilization: .1}},
		},
		"share from amounts, capped": {
			pools: `[{"poolId":"p","meters":[
				{"meterId":"used","used":25,"limit":100,"unit":"requests"},
				{"meterId":"left","remaining":25,"limit":100,"unit":"credits"},
				{"meterId":"over","usedPercent":130}]}]`,
			limits: []providerprotocol.RateLimit{{Name: "p used", Utilization: .25}, {Name: "p left", Utilization: .75}, {Name: "p over", Utilization: 1}},
		},
		"dollar limits are budgets": {
			pools: `[{"poolId":"extra","label":"Extra usage","meters":[
				{"meterId":"cap","label":"Monthly limit","used":12.5,"limit":50,"usedPercent":25,"unit":"USD","resetsAt":"2026-11-01T01:00:00+01:00"},
				{"meterId":"left","remaining":60,"limit":50,"unit":"USD"},
				{"meterId":"share","limit":50,"usedPercent":25,"unit":"USD","resetsAt":"2026-11-01T00:00:00Z"}]}]`,
			budgets: []platforms.ProviderBudget{
				{ID: "extra/cap", Name: "Extra usage Monthly limit", LimitUSD: 50, SpentUSD: 12.5, RemainingUSD: 37.5, ResetsAt: "2026-11-01T00:00:00Z"},
				{ID: "extra/left", Name: "Extra usage left", LimitUSD: 50, RemainingUSD: 50}},
			limits: []providerprotocol.RateLimit{{Name: "Extra usage share", Utilization: .25, ResetsAt: reset.UnixMilli()}},
		},
		"unknown is not zero": {pools: `[{"poolId":"p","state":"exhausted","meters":[
			{"meterId":"balance","remaining":5,"unit":"credits"},{"meterId":"zero","used":0,"limit":0},
			{"meterId":"only-limit","limit":5},{"meterId":"negative","usedPercent":-1},{"meterId":"null","usedPercent":null}]}]`},
	} {
		t.Run(name, func(t *testing.T) {
			var status quotaStatus
			if err := json.Unmarshal([]byte(`{"pools":`+tc.pools+`}`), &status); err != nil {
				t.Fatal(err)
			}
			got := status.account()
			if tc.limits == nil {
				tc.limits = []providerprotocol.RateLimit{}
			}
			if !reflect.DeepEqual(got.RateLimits, tc.limits) || !reflect.DeepEqual(got.Budgets, tc.budgets) {
				t.Fatalf("got %+v", got)
			}
		})
	}
}
