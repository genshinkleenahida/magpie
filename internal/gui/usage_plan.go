package gui

import (
	"encoding/json"
	"maps"
	"net/http"
	"strings"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
)

func usageReportFilter(w http.ResponseWriter, r *http.Request, allowPlan bool) (usage.Filter, bool) {
	q := r.URL.Query()
	f := ledgerFilter(r)
	f.PlanCost = allowPlan && q.Get("costBasis") == "plan"
	if line := q.Get("quotaWindow"); line != "" {
		f.Window = usage.ReportWindowScope(f.Provider, f.Account, line, usage.Clock())
		if f.Window == nil {
			http.Error(w, "The recorded allowance window is unavailable", http.StatusBadRequest)
			return f, false
		}
	}
	return f, true
}

type usagePlanInput struct {
	Provider string                   `json:"provider"`
	Account  string                   `json:"account"`
	Plan     *settings.UsagePlanPrice `json:"plan"`
}

func usagePlanRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/usage/plan", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		p, ok := settings.Load().UsagePlanPrices[usage.ReportPlanKey(q.Get("provider"), q.Get("account"))]
		out := usagePlanInput{}
		if ok {
			out.Plan = &p
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("POST /api/usage/plan", func(w http.ResponseWriter, r *http.Request) {
		var in usagePlanInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "Invalid plan settings", http.StatusBadRequest)
			return
		}
		in.Provider, in.Account = strings.TrimSpace(in.Provider), strings.TrimSpace(in.Account)
		if in.Provider == "" || in.Account == "" || strings.ContainsRune(in.Provider, '\x00') || strings.ContainsRune(in.Account, '\x00') {
			http.Error(w, "An allowance account is required", http.StatusBadRequest)
			return
		}
		if in.Plan != nil {
			if err := in.Plan.Check(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			models := make(map[string]float64, len(in.Plan.Models))
			for model, quota := range in.Plan.Models {
				model = catalog.SameModel(model)
				if _, exists := models[model]; exists || model == "" {
					http.Error(w, "Model quotas must have distinct model IDs", http.StatusBadRequest)
					return
				}
				models[model] = quota
			}
			in.Plan.Models = models
		}
		key := usage.ReportPlanKey(in.Provider, in.Account)
		if err := settings.Edit(func(s *settings.Settings) error {
			s.UsagePlanPrices = maps.Clone(s.UsagePlanPrices)
			if in.Plan == nil {
				delete(s.UsagePlanPrices, key)
				return nil
			}
			if s.UsagePlanPrices == nil {
				s.UsagePlanPrices = map[string]settings.UsagePlanPrice{}
			}
			s.UsagePlanPrices[key] = *in.Plan
			return nil
		}); err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, in)
	})
}
