package codextransport

import (
	"testing"

	"github.com/ocman/ocman/internal/conversationread"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
)

type testPricing struct{}

func (testPricing) CalcCost(model string, input, output, cacheRead, cacheWrite int64) float64 {
	if model != "openai/gpt-5.3-codex" {
		return 0
	}
	return float64(input+output*4+cacheRead+cacheWrite*2) / 1000
}

func TestStoredSessionEstimatedCost(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	p, err := newPlatform(ctx, Config{State: r.store, DataDir: r.data, Version: "test", Pricing: testPricing{}, WaitForMCP: true}, launcher{exe: r.exe, cli: r.exe, acp: r.exe})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)

	config, ok := any(p).(platforms.StoredReadConfigurer)
	if !ok {
		t.Fatal("Codex does not configure stored conversation pricing")
	}
	page := &statev2.Detail{
		Session: statev2.Session{Key: statev2.Key{SessionID: "s"}},
		ConversationTotals: map[string]statev2.ConversationTotals{
			"s": {Models: []statev2.ConversationModelTotal{
				{Provider: "openai", Model: "gpt-5.3-codex", Input: 100, Output: 20, CacheRead: 20},
				{Provider: "openai", Model: "unknown", Input: 500},
			}},
		},
	}
	detail, err := conversationread.Convert(page, config.StoredReadConfig(""), string(p.ID()))
	if err != nil {
		t.Fatal(err)
	}
	if detail.Session.TotalEstCost != 0.2 || detail.Session.TotalCost != 0 || detail.Session.TotalEffectiveCost != 0.2 {
		t.Fatalf("unexpected stored costs: %+v", detail.Session)
	}
	info, err := p.InfoFromStored(ctx, detail)
	if err != nil {
		t.Fatal(err)
	}
	if info.Context.EstCost != 0.2 || info.Context.Cost != 0 {
		t.Fatalf("unexpected session info costs: %+v", info.Context)
	}
}
