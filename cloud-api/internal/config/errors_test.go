package config

import (
	"strings"
	"testing"
)

// The startup log prints this error, so it must say which setting is wrong
// and must not repeat what was in it.
func TestLoadErrorsNameTheSettingButNotItsValue(t *testing.T) {
	const value = "s3cret-put-in-the-wrong-place"
	for _, name := range []string{
		"DATABASE_TIMEOUT", "HISTORY_ENABLED", "RATE_LIMIT_RPS", "RATE_LIMIT_BURST", "RECORDINGS_MAX_BYTES",
		"HISTORY_ROOT_KEY", "CORS_ALLOWED_ORIGINS", "DATABASE_URL", "PLAN_CREDITS", "QUOTA_MONTHLY_MINUTES", "APP_STORE_PRODUCTS",
		"CAPTCHA_SECRET", "CLOUD_API_ADDR",
	} {
		t.Run(name, func(t *testing.T) {
			setValidEnvironment(t)
			t.Setenv(name, value)
			_, err := Load()
			if err == nil {
				t.Fatal("accepted")
			}
			if strings.Contains(err.Error(), value) {
				t.Fatalf("the value is repeated: %v", err)
			}
			if !strings.Contains(err.Error(), name) {
				t.Fatalf("the setting is not named: %v", err)
			}
		})
	}
}

func setValidEnvironment(t *testing.T) {
	t.Helper()
	for name, value := range map[string]string{
		"DATABASE_URL": "postgres://cloud:cloud-dev-only@127.0.0.1:15432/cloud?sslmode=disable", "CORS_ALLOWED_ORIGINS": "http://127.0.0.1:5173",
		"TOKEN_ISSUER": "issuer", "ACCESS_TOKEN_AUDIENCE": "access", "TRANSLATION_SESSION_AUDIENCE": "session",
		"ACCESS_TOKEN_HS256_KEY": strings.Repeat("a", 32), "TRANSLATION_SESSION_HS256_KEY": strings.Repeat("b", 32), "CAPTCHA_SECRET": strings.Repeat("c", 32),
	} {
		t.Setenv(name, value)
	}
	if _, err := Load(); err != nil {
		t.Fatalf("the starting point is not valid: %v", err)
	}
}
