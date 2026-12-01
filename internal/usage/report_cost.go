package usage

import (
	"math"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

func reportAccount(r Record) string {
	if a := r.Account(); a != "" {
		return a
	}
	return r.ProviderKeyName
}

// ReportPlanKey resolves a quota card's displayed key name to the stable
// key ID recorded in new usage rows. Signed-in accounts use their names.
func ReportPlanKey(id, account string) string {
	if p, err := provider.Find(id); err == nil {
		for _, ref := range p.AccountIDs() {
			if ref.Key && strings.EqualFold(ref.User, account) {
				return settings.UsagePlanKey(id, "key:"+ref.ID)
			}
		}
	}
	return settings.UsagePlanKey(id, account)
}

// PlanReportPricer is for the Usage view. All the existing effective
// prices used by exports, key budgets and routing stay on Pricer.
func PlanReportPricer(now time.Time) func(Record) *catalog.Price {
	return planReportPricer(settings.Load().UsagePlanPrices, provider.CachedCards(now),
		provider.QuotaHistories(now.Add(-45*24*time.Hour), "", ""), now, Pricer(), apiPricer())
}

func planReportPricer(plans map[string]settings.UsagePlanPrice, cards []provider.SubscriptionQuota, history []provider.QuotaHistory, now time.Time, normal, list func(Record) *catalog.Price) func(Record) *catalog.Price {
	known := make(map[string]provider.SubscriptionQuota, len(cards))
	for _, q := range cards {
		if q.From == "" && q.User != "" {
			known[settings.UsagePlanKey(q.Provider, q.User)] = q
		}
	}
	dry := dryRuns(cards, history, now)
	valid := make(map[string]bool, len(plans))
	for key, p := range plans {
		valid[key] = p.Check() == nil
	}
	return func(r Record) *catalog.Price {
		owner := r.priceID()
		account := reportAccount(r)
		key := settings.UsagePlanKey(owner, account)
		card := known[key]
		planKey := key
		if r.ProviderKeyID != "" {
			if id := settings.UsagePlanKey(owner, "key:"+r.ProviderKeyID); valid[id] {
				planKey = id
			}
		}
		p, configured := plans[planKey]
		if !configured {
			if card.Plan != "" || owner == "codex" || owner == "claude" {
				return nil
			}
			return normal(r)
		}
		// A reported amount, another computer's call or a call that may
		// have drawn on extra credits has no attributable plan estimate.
		if account == "" || r.Computer != "" || r.Source == "log" || r.IsReported() || r.OwnCost != nil {
			return nil
		}
		for _, d := range dry[key] {
			if d.holds(r.Time) && d.draws(card.Windows, r.Model) {
				return nil
			}
		}
		quota := p.Quota
		model := r.Served
		if model == "" {
			model = r.Model
		}
		if q, ok := p.Models[catalog.SameModel(model)]; ok {
			quota = q
		}
		if quota <= 0 || !valid[planKey] {
			return nil
		}
		pr := holdsPrice(owner, r, list)
		if pr == nil {
			return nil
		}
		f := p.Factor(quota)
		if math.IsInf(f, 0) || math.IsNaN(f) {
			return nil
		}
		weighted := pr.Times(f)
		return &weighted
	}
}
