package httpapi

import (
	"net/http"

	"github.com/dngmeng/cloud-api/internal/domain"
)

type planEntry struct {
	Plan string `json:"plan"`
	// MonthlyCredits is left out when the plan has no limit.
	MonthlyCredits int64 `json:"monthly_credits,omitempty"`
}

type plansResponse struct {
	SecondsPerCredit int64       `json:"seconds_per_credit"`
	Plans            []planEntry `json:"plans"`
}

// publicPlans serves GET /api/v1/plans: what a Credit is worth and what each
// plan on the plans page includes, so a change needs no new app build. It
// needs no authentication. The zero value means the defaults.
func publicPlans(credits domain.PlanCredits) http.HandlerFunc {
	if credits.SecondsPerCredit == 0 {
		credits = domain.DefaultPlanCredits()
	}
	body := plansResponse{SecondsPerCredit: credits.SecondsPerCredit}
	for _, plan := range []string{domain.PlanFree, domain.PlanPro, domain.PlanMax} {
		body.Plans = append(body.Plans, planEntry{Plan: plan, MonthlyCredits: credits.Monthly[plan]})
	}
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, body)
	}
}
