package domain

// PlanCredits is the one place that says what a Credit is worth and how many
// each plan includes per month. The allowances the server enforces and the
// numbers apps show both come from it. Usage itself is always stored in
// seconds, so changing it never rewrites a record.
type PlanCredits struct {
	// SecondsPerCredit is how much translated speech one Credit pays for.
	SecondsPerCredit int64
	// Monthly holds the Credits per plan; 0 means no limit.
	Monthly map[string]int64
}

// DefaultPlanCredits applies when PLAN_CREDITS changes nothing. A trial gets
// its number once, not every month. PlanFree is only shown on the plans page:
// it has no entitlement, so its number is never enforced.
func DefaultPlanCredits() PlanCredits {
	return PlanCredits{SecondsPerCredit: 60, Monthly: map[string]int64{
		PlanFree: 30, QuotaPlanTrial: 30, QuotaPlanPackage: 180, QuotaPlanPro: 300, QuotaPlanMax: 600,
	}}
}

// QuotaLimits converts the enforced plans to seconds.
func (p PlanCredits) QuotaLimits() QuotaLimits {
	limits := QuotaLimits{}
	for _, plan := range []string{QuotaPlanTrial, QuotaPlanPackage, QuotaPlanPro, QuotaPlanMax} {
		limits[plan] = p.Monthly[plan] * p.SecondsPerCredit
	}
	return limits
}
