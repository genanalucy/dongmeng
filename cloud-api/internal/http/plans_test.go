package httpapi

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/config"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

func TestPublicPlans(t *testing.T) {
	router := func(plans domain.PlanCredits) http.Handler {
		return NewRouter(RouterOptions{Config: config.Config{Environment: "test", DatabaseTimeout: time.Second, RateLimitRPS: 1000, RateLimitBurst: 1000, Plans: plans}, Store: &agentContractStore{}, Tokens: agentTestTokenIssuer()})
	}
	for name, tt := range map[string]struct {
		plans domain.PlanCredits
		want  string
	}{
		"defaults": {domain.PlanCredits{}, `{"seconds_per_credit":60,"plans":[{"plan":"free","monthly_credits":30},{"plan":"pro","monthly_credits":300},{"plan":"max","monthly_credits":600}]}`},
		"changed, and no limit on max": {domain.PlanCredits{SecondsPerCredit: 30, Monthly: map[string]int64{"free": 60, "pro": 240, "trial": 5}},
			`{"seconds_per_credit":30,"plans":[{"plan":"free","monthly_credits":60},{"plan":"pro","monthly_credits":240},{"plan":"max"}]}`},
	} {
		t.Run(name, func(t *testing.T) {
			response := request(router(tt.plans), http.MethodGet, "/api/v1/plans", "")
			if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != tt.want {
				t.Fatalf("response = %d %s", response.Code, response.Body)
			}
			if response.Header().Get("Cache-Control") != "no-store" {
				t.Error("an old answer could be kept after the numbers change")
			}
		})
	}
}

// PLAN_CREDITS alone moves both what apps show and what the server enforces.
func TestOneSettingChangesThePlansAndTheAllowance(t *testing.T) {
	for name, value := range map[string]string{
		"DATABASE_URL": "postgres://cloud:cloud-dev-only@127.0.0.1:15432/cloud?sslmode=disable", "CORS_ALLOWED_ORIGINS": "http://127.0.0.1:5173",
		"TOKEN_ISSUER": "issuer", "ACCESS_TOKEN_AUDIENCE": "access", "TRANSLATION_SESSION_AUDIENCE": "session",
		"ACCESS_TOKEN_HS256_KEY": strings.Repeat("a", 32), "TRANSLATION_SESSION_HS256_KEY": strings.Repeat("b", 32), "CAPTCHA_SECRET": strings.Repeat("c", 32),
		"QUOTA_ENABLED": "true", "PLAN_CREDITS": "seconds=30,pro=600,max=0",
	} {
		t.Setenv(name, value)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(RouterOptions{Config: cfg, Store: proStore(9000), Tokens: agentTestTokenIssuer(), Now: func() time.Time { return agentTestNow }})
	response := request(router, http.MethodGet, "/api/v1/plans", "")
	if want := `{"seconds_per_credit":30,"plans":[{"plan":"free","monthly_credits":30},{"plan":"pro","monthly_credits":600},{"plan":"max"}]}`; strings.TrimSpace(response.Body.String()) != want {
		t.Errorf("plans = %d %s", response.Code, response.Body)
	}
	token := adminAccessToken(t, agentTestTokenIssuer(), uuid.New(), domain.RoleUser, agentTestNow)
	response = accountRequest(router, http.MethodGet, "/api/v1/account/quota", token, "")
	if !strings.Contains(response.Body.String(), `"seconds_total":18000,"seconds_used":9000`) {
		t.Errorf("quota = %d %s", response.Code, response.Body)
	}
}
