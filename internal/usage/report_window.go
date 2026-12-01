package usage

import (
	"slices"
	"time"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

// ReportQuotaWindow matches the provider's accounting scope, including
// model-specific windows, against requests attributed to its account.
type ReportQuotaWindow struct {
	owner   string
	window  provider.QuotaWindow
	windows []provider.QuotaWindow
}

func hasReportWindow(w provider.QuotaWindow) bool {
	return !w.Unlimited && !w.Text && w.Family == "" && w.Balance == nil && (!w.Aside || w.PoolWindow())
}

func ReportWindowScope(id, account, line string, now time.Time) *ReportQuotaWindow {
	if account == "" || line == "" {
		return nil
	}
	owner := settings.UsagePlanKey(id, account)
	for _, q := range provider.CachedCards(now) {
		if q.From != "" || settings.UsagePlanKey(q.Provider, q.User) != owner {
			continue
		}
		for _, w := range q.Windows {
			if w.LineName() == line && hasReportWindow(w) {
				return &ReportQuotaWindow{owner, w, q.Windows}
			}
		}
	}
	return nil
}

func (w ReportQuotaWindow) keeps(r Record) bool {
	return r.Computer == "" && r.Source != "log" && !r.IsReported() && !r.IsProbe() &&
		settings.UsagePlanKey(r.priceID(), reportAccount(r)) == w.owner &&
		w.window.CountsIn(w.windows, r.Model)
}

// WithWindowUsageCost adds observed monetary subtotals to live window cards.
func WithWindowUsageCost(cards []provider.SubscriptionQuota, now time.Time) []provider.SubscriptionQuota {
	if len(cards) == 0 {
		return cards
	}
	history := provider.QuotaHistories(now.Add(-45*24*time.Hour), "", "")
	started := withRecordedWindowStarts(cards, history, now)
	return windowUsageCost(started, cards, history, readLogSnapshot(), now, false)
}

func windowUsageCost(cards, scopes []provider.SubscriptionQuota, history []provider.QuotaHistory, log *logSnapshot, now time.Time, historical bool) []provider.SubscriptionQuota {
	type slot struct {
		scope ReportQuotaWindow
		sum   *provider.WindowUsageCost
	}
	out := slices.Clone(cards)
	byAccount := map[string][]slot{}
	windowsByAccount := map[string][]provider.QuotaWindow{}
	for _, q := range scopes {
		if q.From == "" {
			windowsByAccount[settings.UsagePlanKey(q.Provider, q.User)] = q.Windows
		}
	}
	var since time.Time
	for i, q := range out {
		if q.User == "" || q.From != "" || q.Error != "" {
			continue
		}
		owner := settings.UsagePlanKey(q.Provider, q.User)
		cloned := false
		for j, w := range q.Windows {
			if !hasReportWindow(w) {
				continue
			}
			start, end, ok := w.Bounds(readAtOf(q, now))
			if !ok || (!historical && !end.After(now)) || !start.Before(now) {
				continue
			}
			if end.After(now) {
				end = now
			}
			if !start.Before(end) {
				continue
			}
			if since.IsZero() || start.Before(since) {
				since = start
			}
			if !cloned {
				out[i].Windows = slices.Clone(out[i].Windows)
				cloned = true
			}
			sum := &provider.WindowUsageCost{
				From: start, To: end, Window: w.LineName(),
				Partial: log.firstOwn.IsZero() || log.firstOwn.After(start),
			}
			out[i].Windows[j].UsageCost = sum
			ws := q.Windows
			if original := windowsByAccount[owner]; len(original) > 0 {
				ws = original
			}
			byAccount[owner] = append(byAccount[owner], slot{ReportQuotaWindow{owner, w, ws}, sum})
		}
	}
	if since.IsZero() {
		return out
	}
	api := Pricer()
	plan := planReportPricer(settings.Load().UsagePlanPrices, cards, history, now, api, apiPricer())
	add := func(s *provider.WindowMoney, p *catalog.Price, r Record) {
		if p == nil {
			s.Unpriced++
			return
		}
		s.Priced++
		s.Cost += r.CostAt(*p)
	}
	cleared := readCleared()
	log.visit(since, func(r Record) {
		if r.IsRejected() || r.Input+r.Output == 0 || cleared.hides(&r) {
			return
		}
		for _, window := range byAccount[settings.UsagePlanKey(r.priceID(), reportAccount(r))] {
			if !r.Time.Before(window.sum.From) && r.Time.Before(window.sum.To) && window.scope.keeps(r) {
				add(&window.sum.API, api(r), r)
				add(&window.sum.Plan, plan(r), r)
			}
		}
	})
	return out
}
