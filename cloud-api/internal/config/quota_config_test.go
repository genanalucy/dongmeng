package config

import "testing"

func TestPlanCreditsEnv(t *testing.T) {
	plans, err := planCreditsEnv("")
	if err != nil || plans.SecondsPerCredit != 60 {
		t.Fatalf("defaults = %v, %v", plans, err)
	}
	limits := plans.QuotaLimits()
	if limits["trial"] != 1800 || limits["package"] != 10800 || limits["pro"] != 18000 || limits["max"] != 36000 {
		t.Fatalf("default limits = %v", limits)
	}
	if _, enforced := limits["free"]; enforced {
		t.Error("the free plan has no entitlement and must not be enforced")
	}
	plans, err = planCreditsEnv("seconds=30, pro=240, max=0")
	limits = plans.QuotaLimits()
	if err != nil || limits["pro"] != 7200 || limits["max"] != 0 || limits["trial"] != 900 {
		t.Fatalf("overrides = %v, %v", limits, err)
	}
	for _, value := range []string{"pro", "pro=", "pro=-1", "pro=1.5", "gold=10", "seconds=0", "seconds=3601", "pro=1000001"} {
		if _, err := planCreditsEnv(value); err == nil {
			t.Errorf("planCreditsEnv(%q) was accepted", value)
		}
	}
}

// One setting moves both what apps show and what is enforced.
func TestPlanCreditsReachTheLimitsOnlyWhenAllowancesAreOn(t *testing.T) {
	setValidEnvironment(t)
	t.Setenv("PLAN_CREDITS", "seconds=120,pro=100")
	cfg, err := Load()
	if err != nil || cfg.Plans.Monthly["pro"] != 100 || len(cfg.QuotaLimits) != 0 {
		t.Fatalf("switched off = %v %v, %v", cfg.Plans, cfg.QuotaLimits, err)
	}
	t.Setenv("QUOTA_ENABLED", "true")
	if cfg, err = Load(); err != nil || cfg.QuotaLimits["pro"] != 12000 {
		t.Fatalf("switched on = %v, %v", cfg.QuotaLimits, err)
	}
}
