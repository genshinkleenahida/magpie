package usage

import (
	"math"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

func TestUsagePlanReportPricesByAccountAndTier(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	standard := &catalog.Price{Output: 10}
	list := func(r Record) *catalog.Price {
		if r.TierSent == "ultrafast" {
			p := standard.Times(3)
			return &p
		}
		return standard
	}
	config := map[string]settings.UsagePlanPrice{
		settings.UsagePlanKey("codex", "one"):           {Price: 10, Quota: 100, PricePer: "week", QuotaPer: "week"},
		settings.UsagePlanKey("codex", "two"):           {Price: 20, Quota: 100, PricePer: "week", QuotaPer: "week", Models: map[string]float64{catalog.SameModel("gpt-6.2-sol"): 200}},
		settings.UsagePlanKey("coding-plan", "key two"): {Price: 50, Quota: 100, PricePer: "month", QuotaPer: "month"},
	}
	cards := []provider.SubscriptionQuota{{Provider: "codex", User: "missing", Plan: "Pro"}}
	price := planReportPricer(config, cards, nil, now, list, list)
	r := Record{Time: now, Provider: "codex", ProviderAccount: "ONE", Model: "gpt-6.2-sol", Output: 100_000, TierSent: "ultrafast"}
	for _, tt := range []struct {
		name, provider, account, key string
		want                         float64
		priced                       bool
	}{
		{"included tier", "codex", "ONE", "", .6, true},
		{"different account and model quota", "codex", "two", "", .6, true},
		{"missing subscription config", "codex", "missing", "", 0, false},
		{"API calls", "openai", "", "", 3, true},
		{"subscription key", "coding-plan", "", "Key Two", 1.5, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			call := r
			call.Provider, call.ProviderAccount, call.ProviderKeyName = tt.provider, tt.account, tt.key
			got := price(call)
			if (got != nil) != tt.priced {
				t.Fatalf("price = %v, want priced = %t", got, tt.priced)
			}
			if got != nil && math.Abs(call.CostAt(*got)-tt.want) > 1e-9 {
				t.Fatalf("cost = %v, want %v", call.CostAt(*got), tt.want)
			}
		})
	}
	config[settings.UsagePlanKey("codex", "one")] = settings.UsagePlanPrice{Price: 15, Quota: 100, PricePer: "week", QuotaPer: "week"}
	price = planReportPricer(config, cards, nil, now, list, list)
	if got := r.CostAt(*price(r)); math.Abs(got-.9) > 1e-9 {
		t.Fatalf("reloaded pricing = %v, want 0.9", got)
	}
	r.Computer = "synced"
	if got := price(r); got != nil {
		t.Fatalf("another computer's attributed estimate = %v, want unknown", got)
	}
	r.Computer = ""
	cost := 9.0
	r.OwnCost = &cost
	if got := price(r); got != nil {
		t.Fatalf("reported monetary charge was allocated to the plan: %v", got)
	}
}

func TestUsageResetReportKeepsExactBounds(t *testing.T) {
	start := time.Date(2026, 12, 1, 9, 0, 17, 300_000_000, time.UTC)
	end := start.Add(5 * time.Hour)
	p, ok := RangeOf(start.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano))
	if !ok || !p.Since(end.Add(time.Hour)).Equal(start) || !p.Until(end.Add(time.Hour)).Equal(end) {
		t.Fatalf("range = %q, want [%v, %v)", p, start, end)
	}
	records := []Record{{Time: start.Add(-time.Nanosecond)}, {Time: start}, {Time: end.Add(-time.Nanosecond)}, {Time: end}}
	u := newSummaryRun(p, end, start, nil)
	var seen []time.Time
	u.read(func(add func(Record)) {
		for _, r := range records {
			add(r)
		}
	}, func(r Record) { seen = append(seen, r.Time) })
	if len(seen) != 2 || !seen[0].Equal(start) || !seen[1].Equal(end.Add(-time.Nanosecond)) {
		t.Fatalf("counted starts = %v", seen)
	}
}

func TestUsageWindowReportScopeUsesAccountAndModel(t *testing.T) {
	scope := ReportQuotaWindow{
		owner:  settings.UsagePlanKey("claude", "test@example.test"),
		window: provider.QuotaWindow{Model: "opus"},
	}
	call := Record{Provider: "claude", ProviderAccount: "TEST@example.test", Model: "claude-opus-5-5"}
	if !scope.keeps(call) {
		t.Fatal("the matching subscription request was excluded")
	}
	call.Model = "claude-sonnet-5"
	if scope.keeps(call) {
		t.Fatal("a different model was counted in the Opus window")
	}
	call.Model, call.ProviderAccount = "claude-opus-5-5", "other@example.test"
	if scope.keeps(call) {
		t.Fatal("a different subscription account was counted")
	}
}
