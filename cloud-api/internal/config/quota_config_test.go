package config

import "testing"

func TestQuotaLimitsEnv(t *testing.T) {
	limits, err := quotaLimitsEnv("")
	if err != nil || limits["trial"] != 1800 || limits["package"] != 10800 || limits["pro"] != 10800 || limits["max"] != 28800 {
		t.Fatalf("defaults = %v, %v", limits, err)
	}
	limits, err = quotaLimitsEnv("pro=240, max=0")
	if err != nil || limits["pro"] != 14400 || limits["max"] != 0 || limits["trial"] != 1800 {
		t.Fatalf("overrides = %v, %v", limits, err)
	}
	for _, value := range []string{"pro", "pro=", "pro=-1", "pro=1.5", "gold=10"} {
		if _, err := quotaLimitsEnv(value); err == nil {
			t.Errorf("quotaLimitsEnv(%q) was accepted", value)
		}
	}
}
