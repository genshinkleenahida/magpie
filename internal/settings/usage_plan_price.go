package settings

import (
	"fmt"
	"math"
	"strings"
)

// UsagePlanPrice values a subscription in the Usage report. Quota is the
// allowance's value at the same list rates the quota card uses.
type UsagePlanPrice struct {
	Price    float64            `json:"price"`
	PricePer string             `json:"pricePer"`
	Quota    float64            `json:"quota,omitempty"`
	QuotaPer string             `json:"quotaPer"`
	Models   map[string]float64 `json:"models,omitempty"`
}

// UsagePlanKey follows the account identity used by the quota ledger.
func UsagePlanKey(provider, account string) string {
	return provider + "\x00" + strings.ToLower(strings.TrimSpace(account))
}

func (p UsagePlanPrice) Check() error {
	if !finiteNonnegative(p.Price) || !finiteNonnegative(p.Quota) {
		return fmt.Errorf("plan price and quota must be finite and non-negative")
	}
	if (p.PricePer != "week" && p.PricePer != "month") || (p.QuotaPer != "week" && p.QuotaPer != "month") {
		return fmt.Errorf("choose week or month for the plan price and quota")
	}
	if p.Quota == 0 && len(p.Models) == 0 {
		return fmt.Errorf("enter a positive default or per-model quota")
	}
	for model, quota := range p.Models {
		if strings.TrimSpace(model) == "" || !finiteNonnegative(quota) || quota == 0 {
			return fmt.Errorf("each model quota needs a model and a finite positive value")
		}
	}
	return nil
}

func finiteNonnegative(n float64) bool {
	return n >= 0 && !math.IsInf(n, 0)
}

// Factor converts an allowance value to the proportional plan fee.
func (p UsagePlanPrice) Factor(quota float64) float64 {
	const weeksPerMonth = 52.0 / 12
	f := p.Price / quota
	if p.PricePer == p.QuotaPer {
		return f
	}
	if p.PricePer == "month" {
		return f / weeksPerMonth
	}
	return f * weeksPerMonth
}
