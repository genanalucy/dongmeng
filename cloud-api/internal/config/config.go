// Package config loads and validates cloud-api runtime configuration.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net"
	"net/mail"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/dngmeng/cloud-api/internal/historycrypto"
	"github.com/dngmeng/cloud-api/internal/recordings"
	"github.com/dngmeng/cloud-api/internal/speechlang"
)

const (
	defaultAddress            = ":8080"
	defaultDatabaseTimeout    = 2 * time.Second
	defaultShutdownTimeout    = 3 * time.Second // running translations survive about 2 seconds without the Cloud
	defaultReadTimeout        = 10 * time.Second
	defaultReadHeaderTimeout  = 5 * time.Second
	defaultWriteTimeout       = 15 * time.Second
	defaultIdleTimeout        = 60 * time.Second
	defaultRateLimitRPS       = 10.0
	defaultRateLimitBurst     = 20
	defaultSMTPHost           = "127.0.0.1"
	defaultSMTPPort           = 25
	defaultSMTPConnectTimeout = 5 * time.Second
	defaultSMTPSendTimeout    = 10 * time.Second
	// The app records about 14 MB per hour: 7 hours per recording and roughly
	// 150 hours per user.
	defaultRecordingsMaxBytes     = int64(100 << 20)
	defaultRecordingsUserMaxBytes = int64(2 << 30)
)

// Config contains all runtime settings. Secret values must never be logged.
type Config struct {
	Environment                      string
	Address                          string
	DatabaseURL                      string
	AllowedOrigins                   []string
	DatabaseTimeout                  time.Duration
	ShutdownTimeout                  time.Duration
	ReadTimeout                      time.Duration
	ReadHeaderTimeout                time.Duration
	WriteTimeout                     time.Duration
	IdleTimeout                      time.Duration
	RateLimitRPS                     float64
	RateLimitBurst                   int
	TokenIssuer                      string
	AccessAudience                   string
	SessionAudience                  string
	AccessSecret                     string
	SessionSecret                    string
	EmailVerificationEnabled         bool
	SMTPHost                         string
	SMTPPort                         int
	SMTPFrom                         string
	SMTPConnectTimeout               time.Duration
	SMTPSendTimeout                  time.Duration
	EmailVerificationRateLimitSecret string
	// EmailSignInEnabled (EMAIL_SIGN_IN_ENABLED) turns on sign-in by a code
	// sent to an email address. It needs the SMTP settings and
	// EMAIL_SIGN_IN_SECRET, which keys the stored code hashes.
	EmailSignInEnabled bool
	EmailSignInSecret  string
	// CaptchaSecret backs captcha answer hashing and per-IP rate-limit keys.
	// It is required unconditionally because captcha registration is the only
	// registration path; a missing secret must stop startup, not weaken it.
	CaptchaSecret string
	// AgentServiceToken authenticates the internal Agent service boundary at
	// POST /internal/v1/agent/translation-sessions/authorize. The route is
	// mounted only when it is set, and production requires it (fail closed).
	AgentServiceToken string
	HistoryEnabled    bool
	HistoryRootKey    []byte
	HistoryKeyVersion int
	// Optional cloud copies of recordings, stored encrypted under the history
	// key in RecordingsDir. Off by default: audio normally stays on the phone.
	RecordingsEnabled      bool
	RecordingsDir          string
	RecordingsMaxBytes     int64
	RecordingsUserMaxBytes int64
	AppUpdate              AppUpdate
	// Plans says what a Credit is worth and what each plan includes. Set by
	// PLAN_CREDITS ("seconds=60,pro=300,max=600"); 0 means no limit.
	Plans domain.PlanCredits
	// QuotaLimits is Plans in seconds. It stays empty, and allowances off,
	// until QUOTA_ENABLED is true.
	QuotaLimits domain.QuotaLimits
	// AppleSignInAudiences lists the iOS bundle identifiers accepted as the
	// audience of Sign in with Apple identity tokens (APPLE_SIGN_IN_AUDIENCES,
	// comma separated). Empty disables POST /api/v1/auth/apple.
	AppleSignInAudiences []string
	// App Store purchases. APP_STORE_PRODUCTS maps product IDs to plans
	// ("com.livetrans.pro.monthly=pro,..."); empty disables purchases.
	// APP_STORE_BUNDLE_IDS defaults to APPLE_SIGN_IN_AUDIENCES and
	// APP_STORE_ENVIRONMENTS to "Production" (add "Sandbox" for TestFlight).
	AppStoreProducts     map[string]string
	AppStoreBundleIDs    []string
	AppStoreEnvironments []string
	// SpeechLanguages is published at GET /api/v1/languages. It is parsed
	// from LIVETRANS_SPEECH_LANGUAGES by the same speechlang parser the Agent
	// uses for its start whitelist; the zero value means the zh, en, fr, vi
	// default.
	SpeechLanguages speechlang.List
}

// AppUpdate is public OTA metadata. It is disabled unless every required field
// is configured and validated; a partial configuration never becomes a broken
// update response.
type AppUpdate struct {
	Enabled      bool
	PackageName  string
	VersionCode  int
	VersionName  string
	APKURL       string
	APKSHA256    string
	ReleaseNotes string
	ForceUpdate  bool
}

// Load reads environment variables and validates the resulting configuration.
func (u AppUpdate) Validate() error {
	if !u.Enabled {
		return nil
	}
	if u.PackageName == "" || u.VersionCode <= 0 || u.VersionName == "" || u.APKURL == "" || u.APKSHA256 == "" {
		return errors.New("APP_UPDATE requires package name, positive version code, version name, APK URL, and SHA-256")
	}
	parsed, err := url.Parse(u.APKURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return errors.New("APP_UPDATE_APK_URL must be an absolute HTTPS URL without credentials or fragment")
	}
	if len(u.APKSHA256) != 64 {
		return errors.New("APP_UPDATE_APK_SHA256 must be a SHA-256 hex digest")
	}
	for _, char := range u.APKSHA256 {
		if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') || (char >= 'A' && char <= 'F')) {
			return errors.New("APP_UPDATE_APK_SHA256 must be a SHA-256 hex digest")
		}
	}
	return nil
}

func Load() (Config, error) {
	cfg := Config{
		Environment:                      envOrDefault("CLOUD_API_ENV", "development"),
		Address:                          envOrDefault("CLOUD_API_ADDR", defaultAddress),
		DatabaseURL:                      strings.TrimSpace(os.Getenv("DATABASE_URL")),
		AllowedOrigins:                   splitCSV(os.Getenv("CORS_ALLOWED_ORIGINS")),
		AppleSignInAudiences:             splitCSV(os.Getenv("APPLE_SIGN_IN_AUDIENCES")),
		AppStoreBundleIDs:                splitCSV(os.Getenv("APP_STORE_BUNDLE_IDS")),
		AppStoreEnvironments:             splitCSV(os.Getenv("APP_STORE_ENVIRONMENTS")),
		DatabaseTimeout:                  defaultDatabaseTimeout,
		ShutdownTimeout:                  defaultShutdownTimeout,
		ReadTimeout:                      defaultReadTimeout,
		ReadHeaderTimeout:                defaultReadHeaderTimeout,
		WriteTimeout:                     defaultWriteTimeout,
		IdleTimeout:                      defaultIdleTimeout,
		RateLimitRPS:                     defaultRateLimitRPS,
		RateLimitBurst:                   defaultRateLimitBurst,
		TokenIssuer:                      strings.TrimSpace(os.Getenv("TOKEN_ISSUER")),
		AccessAudience:                   strings.TrimSpace(os.Getenv("ACCESS_TOKEN_AUDIENCE")),
		SessionAudience:                  strings.TrimSpace(os.Getenv("TRANSLATION_SESSION_AUDIENCE")),
		AccessSecret:                     os.Getenv("ACCESS_TOKEN_HS256_KEY"),
		SessionSecret:                    os.Getenv("TRANSLATION_SESSION_HS256_KEY"),
		SMTPHost:                         envOrDefault("SMTP_HOST", defaultSMTPHost),
		SMTPPort:                         defaultSMTPPort,
		SMTPFrom:                         strings.TrimSpace(os.Getenv("SMTP_FROM")),
		SMTPConnectTimeout:               defaultSMTPConnectTimeout,
		SMTPSendTimeout:                  defaultSMTPSendTimeout,
		EmailVerificationRateLimitSecret: os.Getenv("EMAIL_VERIFICATION_RATE_LIMIT_SECRET"),
		EmailSignInSecret:                os.Getenv("EMAIL_SIGN_IN_SECRET"),
		CaptchaSecret:                    strings.TrimSpace(os.Getenv("CAPTCHA_SECRET")),
		AgentServiceToken:                strings.TrimSpace(os.Getenv("CLOUD_API_AGENT_SERVICE_TOKEN")),
		AppUpdate: AppUpdate{
			PackageName:  strings.TrimSpace(os.Getenv("APP_UPDATE_PACKAGE_NAME")),
			VersionName:  strings.TrimSpace(os.Getenv("APP_UPDATE_VERSION_NAME")),
			APKURL:       strings.TrimSpace(os.Getenv("APP_UPDATE_APK_URL")),
			APKSHA256:    strings.TrimSpace(os.Getenv("APP_UPDATE_APK_SHA256")),
			ReleaseNotes: strings.TrimSpace(os.Getenv("APP_UPDATE_RELEASE_NOTES")),
		},
	}
	speechLanguages, err := speechlang.FromEnv(os.Getenv)
	if err != nil {
		return Config{}, err
	}
	cfg.SpeechLanguages = speechLanguages
	historyRootKey, err := base64StdEnv("HISTORY_ROOT_KEY")
	if err != nil {
		return Config{}, err
	}
	cfg.HistoryRootKey = historyRootKey

	if cfg.DatabaseTimeout, err = durationEnv("DATABASE_TIMEOUT", cfg.DatabaseTimeout); err != nil {
		return Config{}, err
	}
	if cfg.ShutdownTimeout, err = durationEnv("SHUTDOWN_TIMEOUT", cfg.ShutdownTimeout); err != nil {
		return Config{}, err
	}
	if cfg.ReadTimeout, err = durationEnv("HTTP_READ_TIMEOUT", cfg.ReadTimeout); err != nil {
		return Config{}, err
	}
	if cfg.ReadHeaderTimeout, err = durationEnv("HTTP_READ_HEADER_TIMEOUT", cfg.ReadHeaderTimeout); err != nil {
		return Config{}, err
	}
	if cfg.WriteTimeout, err = durationEnv("HTTP_WRITE_TIMEOUT", cfg.WriteTimeout); err != nil {
		return Config{}, err
	}
	if cfg.IdleTimeout, err = durationEnv("HTTP_IDLE_TIMEOUT", cfg.IdleTimeout); err != nil {
		return Config{}, err
	}
	if cfg.RateLimitRPS, err = floatEnv("RATE_LIMIT_RPS", cfg.RateLimitRPS); err != nil {
		return Config{}, err
	}
	if cfg.RateLimitBurst, err = intEnv("RATE_LIMIT_BURST", cfg.RateLimitBurst); err != nil {
		return Config{}, err
	}
	if cfg.EmailSignInEnabled, err = boolEnv("EMAIL_SIGN_IN_ENABLED", false); err != nil {
		return Config{}, err
	}
	if cfg.EmailVerificationEnabled, err = boolEnv("EMAIL_VERIFICATION_ENABLED", false); err != nil {
		return Config{}, err
	}
	if cfg.AppStoreProducts, err = appStoreProductsEnv(os.Getenv("APP_STORE_PRODUCTS")); err != nil {
		return Config{}, err
	}
	if len(cfg.AppStoreBundleIDs) == 0 {
		cfg.AppStoreBundleIDs = cfg.AppleSignInAudiences
	}
	if len(cfg.AppStoreEnvironments) == 0 {
		cfg.AppStoreEnvironments = []string{"Production"}
	}
	if cfg.HistoryEnabled, err = boolEnv("HISTORY_ENABLED", false); err != nil {
		return Config{}, err
	}
	if cfg.HistoryKeyVersion, err = intEnv("HISTORY_KEY_VERSION", 0); err != nil {
		return Config{}, err
	}
	if cfg.RecordingsEnabled, err = boolEnv("RECORDINGS_ENABLED", false); err != nil {
		return Config{}, err
	}
	cfg.RecordingsDir = strings.TrimSpace(os.Getenv("RECORDINGS_DIR"))
	if cfg.RecordingsMaxBytes, err = int64Env("RECORDINGS_MAX_BYTES", defaultRecordingsMaxBytes); err != nil {
		return Config{}, err
	}
	if cfg.RecordingsUserMaxBytes, err = int64Env("RECORDINGS_USER_MAX_BYTES", defaultRecordingsUserMaxBytes); err != nil {
		return Config{}, err
	}
	quotaEnabled, err := boolEnv("QUOTA_ENABLED", false)
	if err != nil {
		return Config{}, err
	}
	if strings.TrimSpace(os.Getenv("QUOTA_MONTHLY_MINUTES")) != "" {
		return Config{}, errors.New("QUOTA_MONTHLY_MINUTES is gone; set the plans in PLAN_CREDITS")
	}
	if cfg.Plans, err = planCreditsEnv(os.Getenv("PLAN_CREDITS")); err != nil {
		return Config{}, err
	}
	if quotaEnabled {
		cfg.QuotaLimits = cfg.Plans.QuotaLimits()
	}
	if cfg.AppUpdate.VersionCode, err = intEnv("APP_UPDATE_VERSION_CODE", 0); err != nil {
		return Config{}, err
	}
	if cfg.AppUpdate.ForceUpdate, err = boolEnv("APP_UPDATE_FORCE", false); err != nil {
		return Config{}, err
	}
	cfg.AppUpdate.Enabled = cfg.AppUpdate.VersionCode > 0 || cfg.AppUpdate.PackageName != "" || cfg.AppUpdate.VersionName != "" || cfg.AppUpdate.APKURL != "" || cfg.AppUpdate.APKSHA256 != ""
	if cfg.SMTPPort, err = intEnv("SMTP_PORT", cfg.SMTPPort); err != nil {
		return Config{}, err
	}
	if cfg.SMTPConnectTimeout, err = durationEnv("SMTP_CONNECT_TIMEOUT", cfg.SMTPConnectTimeout); err != nil {
		return Config{}, err
	}
	if cfg.SMTPSendTimeout, err = durationEnv("SMTP_SEND_TIMEOUT", cfg.SMTPSendTimeout); err != nil {
		return Config{}, err
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate enforces safe, explicit network and database settings.
func (c Config) Validate() error {
	var problems []string

	switch c.Environment {
	case "development", "test", "staging", "production":
	default:
		problems = append(problems, "CLOUD_API_ENV must be development, test, staging, or production")
	}
	if err := validateAddress(c.Address); err != nil {
		problems = append(problems, "CLOUD_API_ADDR is invalid")
	}
	if err := validateDatabaseURL(c.DatabaseURL, c.Environment); err != nil {
		problems = append(problems, err.Error())
	}
	if len(c.AllowedOrigins) == 0 {
		problems = append(problems, "CORS_ALLOWED_ORIGINS must contain at least one explicit origin")
	}
	for _, origin := range c.AllowedOrigins {
		if err := validateOrigin(origin, c.Environment); err != nil {
			problems = append(problems, err.Error())
		}
	}
	if err := c.AppUpdate.Validate(); err != nil {
		problems = append(problems, err.Error())
	}
	if c.DatabaseTimeout <= 0 {
		problems = append(problems, "DATABASE_TIMEOUT must be positive")
	}
	if c.ShutdownTimeout <= 0 {
		problems = append(problems, "SHUTDOWN_TIMEOUT must be positive")
	}
	if c.ReadTimeout <= 0 {
		problems = append(problems, "HTTP_READ_TIMEOUT must be positive")
	}
	if c.ReadHeaderTimeout <= 0 {
		problems = append(problems, "HTTP_READ_HEADER_TIMEOUT must be positive")
	}
	if c.WriteTimeout <= 0 {
		problems = append(problems, "HTTP_WRITE_TIMEOUT must be positive")
	}
	if c.IdleTimeout <= 0 {
		problems = append(problems, "HTTP_IDLE_TIMEOUT must be positive")
	}
	if c.RateLimitRPS <= 0 || math.IsNaN(c.RateLimitRPS) || math.IsInf(c.RateLimitRPS, 0) {
		problems = append(problems, "RATE_LIMIT_RPS must be a finite positive number")
	}
	if c.RateLimitBurst <= 0 {
		problems = append(problems, "RATE_LIMIT_BURST must be positive")
	}
	if strings.TrimSpace(c.TokenIssuer) == "" || strings.TrimSpace(c.AccessAudience) == "" || strings.TrimSpace(c.SessionAudience) == "" || c.AccessAudience == c.SessionAudience || len(c.AccessSecret) < 32 || len(c.SessionSecret) < 32 || c.AccessSecret == c.SessionSecret {
		problems = append(problems, "token issuer, distinct audiences, and distinct 32-byte token keys are required")
	}
	// EMAIL_VERIFICATION_ENABLED is retained for rollback configuration
	// compatibility only. It no longer enables any registration route: the
	// email verification endpoints stay disabled and registration always
	// requires a captcha, with CAPTCHA_SECRET enforced below.
	if c.EmailVerificationEnabled && len(c.EmailVerificationRateLimitSecret) < 32 {
		problems = append(problems, "EMAIL_VERIFICATION_RATE_LIMIT_SECRET must be at least 32 bytes")
	}
	if c.EmailSignInEnabled && len(c.EmailSignInSecret) < 32 {
		problems = append(problems, "EMAIL_SIGN_IN_SECRET must be at least 32 bytes")
	}
	if c.EmailVerificationEnabled || c.EmailSignInEnabled {
		if err := validateSMTPHost(c.SMTPHost, c.Environment); err != nil {
			problems = append(problems, err.Error())
		}
		if c.SMTPPort < 1 || c.SMTPPort > 65535 {
			problems = append(problems, "SMTP_PORT must be between 1 and 65535")
		}
		sender, err := mail.ParseAddress(c.SMTPFrom)
		if err != nil || sender.Address != c.SMTPFrom {
			problems = append(problems, "SMTP_FROM must be a valid sender address")
		}
		if c.SMTPConnectTimeout <= 0 {
			problems = append(problems, "SMTP_CONNECT_TIMEOUT must be positive")
		}
		if c.SMTPSendTimeout <= 0 {
			problems = append(problems, "SMTP_SEND_TIMEOUT must be positive")
		}
	}
	if len(c.CaptchaSecret) < 32 {
		problems = append(problems, "CAPTCHA_SECRET must be at least 32 bytes")
	}
	// The internal Agent authorization boundary fails closed: when the shared
	// service token is configured it must meet the same minimum entropy as the
	// other signing secrets, and production deployments must configure it so
	// the Agent can always reach an authenticated authorization endpoint.
	if c.AgentServiceToken != "" && len(c.AgentServiceToken) < 32 {
		problems = append(problems, "CLOUD_API_AGENT_SERVICE_TOKEN must be at least 32 bytes")
	}
	if c.Environment == "production" && c.AgentServiceToken == "" {
		problems = append(problems, "CLOUD_API_AGENT_SERVICE_TOKEN is required in production")
	}
	// History fail-closed gate: an enabled runtime refuses to start without a
	// high-entropy root key and a positive key version. Key material itself is
	// never included in validation messages.
	if c.HistoryEnabled {
		if err := historycrypto.ValidateRootKey(c.HistoryRootKey); err != nil {
			problems = append(problems, "HISTORY_ROOT_KEY must decode to a high-entropy key of at least 32 bytes")
		}
		if c.HistoryKeyVersion < 1 {
			problems = append(problems, "HISTORY_KEY_VERSION must be a positive integer")
		}
	}
	// Recordings fail closed the same way: they reuse the history cipher and
	// need a directory that exists and accepts files before anything is served.
	if c.RecordingsEnabled {
		if !c.HistoryEnabled {
			problems = append(problems, "RECORDINGS_ENABLED requires HISTORY_ENABLED")
		}
		if err := recordings.ValidateDirectory(c.RecordingsDir); err != nil {
			problems = append(problems, "RECORDINGS_DIR must be the absolute path of an existing writable directory")
		}
		if c.RecordingsMaxBytes < 1 || c.RecordingsUserMaxBytes < c.RecordingsMaxBytes {
			problems = append(problems, "RECORDINGS_MAX_BYTES must be positive and not exceed RECORDINGS_USER_MAX_BYTES")
		}
	}

	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

func validateSMTPHost(host, environment string) error {
	host = strings.TrimSpace(host)
	if host == "" {
		return errors.New("SMTP_HOST is required")
	}
	if environment == "production" && host != "localhost" && host != "127.0.0.1" {
		return errors.New("SMTP_HOST must be localhost or 127.0.0.1 in production")
	}
	return nil
}

func validateAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if host != "" && net.ParseIP(host) == nil && host != "localhost" {
		return errors.New("host must be empty, localhost, or an IP address")
	}
	parsedPort, err := strconv.Atoi(port)
	if err != nil || parsedPort < 1 || parsedPort > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	return nil
}

func validateDatabaseURL(value, environment string) error {
	if value == "" {
		return errors.New("DATABASE_URL is required")
	}
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") || parsed.Host == "" || parsed.User == nil || parsed.User.Username() == "" || strings.Trim(parsed.Path, "/") == "" {
		return errors.New("DATABASE_URL must be a postgres URL with host, user, and database name")
	}
	if environment == "production" && strings.EqualFold(parsed.Query().Get("sslmode"), "disable") {
		return errors.New("DATABASE_URL must not disable TLS in production")
	}
	return nil
}

func validateOrigin(origin, environment string) error {
	if origin == "*" {
		return errors.New("CORS_ALLOWED_ORIGINS does not permit wildcard origins")
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return errors.New("CORS_ALLOWED_ORIGINS contains an invalid origin")
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return errors.New("CORS_ALLOWED_ORIGINS entries must use http or https")
	}
	if environment != "development" && environment != "test" && parsed.Scheme != "https" {
		return errors.New("CORS_ALLOWED_ORIGINS entries must use https outside development/test")
	}
	return nil
}

func envOrDefault(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

// appStoreProductsEnv parses "productID=plan,productID=plan" where plan is
// "pro" or "max". Any malformed entry stops startup.
func appStoreProductsEnv(value string) (map[string]string, error) {
	products := make(map[string]string)
	for _, item := range splitCSV(value) {
		productID, plan, ok := strings.Cut(item, "=")
		productID, plan = strings.TrimSpace(productID), strings.TrimSpace(plan)
		if !ok || productID == "" || len(productID) > 128 || (plan != "pro" && plan != "max") {
			return nil, errors.New("APP_STORE_PRODUCTS entries must be productID=pro or productID=max")
		}
		products[productID] = plan
	}
	return products, nil
}

// planCreditsEnv applies "seconds=60,plan=credits" on top of the default
// plans. Any malformed entry stops startup.
func planCreditsEnv(value string) (domain.PlanCredits, error) {
	plans := domain.DefaultPlanCredits()
	for _, item := range splitCSV(value) {
		name, text, _ := strings.Cut(item, "=")
		name = strings.TrimSpace(name)
		number, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		_, known := plans.Monthly[name]
		switch {
		case err == nil && name == "seconds" && number >= 1 && number <= 3600:
			plans.SecondsPerCredit = number
		case err == nil && known && number >= 0 && number <= 1_000_000:
			plans.Monthly[name] = number
		default:
			return domain.PlanCredits{}, errors.New("PLAN_CREDITS entries must be seconds=1 to 3600, or free, trial, package, pro or max =credits")
		}
	}
	return plans, nil
}

func splitCSV(value string) []string {
	seen := make(map[string]struct{})
	var values []string
	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, exists := seen[item]; exists {
			continue
		}
		seen[item] = struct{}{}
		values = append(values, item)
	}
	return values
}

func durationEnv(name string, fallback time.Duration) (time.Duration, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration", name)
	}
	return parsed, nil
}

func boolEnv(name string, fallback bool) (bool, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", name)
	}
	return parsed, nil
}

func floatEnv(name string, fallback float64) (float64, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be numeric", name)
	}
	return parsed, nil
}

func intEnv(name string, fallback int) (int, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer", name)
	}
	return parsed, nil
}

func int64Env(name string, fallback int64) (int64, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer", name)
	}
	return parsed, nil
}

// base64StdEnv decodes a standard-base64 secret. The value is never echoed.
func base64StdEnv(name string) ([]byte, error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return nil, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(decoded) == 0 {
		return nil, fmt.Errorf("%s must be non-empty standard base64", name)
	}
	return decoded, nil
}
