// Package httpapi defines the cloud-api HTTP boundary.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/config"
	"github.com/dngmeng/cloud-api/internal/historycrypto"
	"github.com/go-chi/chi/v5"
)

type Readiness interface{ Ping(context.Context) error }
type RouterOptions struct {
	Config                   config.Config
	Database                 Readiness
	Store                    businessStore
	Tokens                   auth.TokenIssuer
	Logger                   *slog.Logger
	Version                  string
	Now                      func() time.Time
	Verification             PhoneVerificationService
	RegistrationVerification *auth.EmailRegistrationService
	// HistoryCipher is present only after HISTORY_ENABLED's fail-closed config
	// validation has succeeded. A nil cipher leaves every history route absent.
	HistoryCipher *historycrypto.Cipher
	// Captcha backs GET /api/v1/auth/captcha and POST /api/v1/auth/register.
	// Registration is captcha-only; a nil service keeps both endpoints fail
	// closed.
	Captcha *auth.CaptchaService
	// AppleSignIn enables POST /api/v1/auth/apple; nil keeps the route
	// mounted but failing closed with 503 apple_sign_in_not_enabled.
	AppleSignIn *auth.AppleVerifier
	// EmailSignIn enables sign-in by a code sent to an email address; nil
	// keeps both routes failing closed with 503 email_sign_in_not_enabled.
	EmailSignIn *auth.EmailSignInService
	// AppStore enables App Store purchases, restore and server notifications;
	// nil keeps those routes failing closed with 503 app_store_not_enabled.
	AppStore *AppStoreOptions
	// Recordings is present only after RECORDINGS_ENABLED's fail-closed config
	// validation has succeeded; nil leaves every recording route absent.
	Recordings *RecordingOptions
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func NewRouter(options RouterOptions) http.Handler {
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}
	version := options.Version
	if version == "" {
		version = "dev"
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	router := chi.NewRouter()
	router.Use(RequestID)
	router.Use(AccessLog(logger))
	router.Use(Recoverer(logger))
	router.Use(CORS(options.Config.AllowedOrigins))
	limiter := NewLimiter(options.Config.RateLimitRPS, options.Config.RateLimitBurst)
	// Only the signature and the lifetime are checked here, without the
	// database; api.require still decides who may do what.
	limiter.Account = func(r *http.Request) string {
		raw, ok := bearer(r.Header.Values("Authorization"))
		if !ok {
			return ""
		}
		claims, err := options.Tokens.ParseAccessAt(raw, now())
		if err != nil {
			return ""
		}
		return claims.Subject
	}
	router.Use(limiter.Middleware)
	router.Use(noStore)
	router.NotFound(func(w http.ResponseWriter, r *http.Request) { writeError(w, r, 404, "not_found") })
	router.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) { writeError(w, r, 405, "method_not_allowed") })
	health := func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]string{"status": "ok", "service": "cloud-api"})
	}
	ready := func(w http.ResponseWriter, r *http.Request) {
		if options.Database == nil {
			writeError(w, r, 503, "not_ready")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), options.Config.DatabaseTimeout)
		defer cancel()
		if options.Database.Ping(ctx) != nil {
			writeError(w, r, 503, "not_ready")
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ready", "service": "cloud-api"})
	}
	publicConfig := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]string{"environment": options.Config.Environment, "service": "cloud-api", "version": version})
	}
	router.Get("/healthz", health)
	router.Get("/readyz", ready)
	router.Get("/api/v1/health", health)
	router.Get("/api/v1/ready", ready)
	router.Get("/api/v1/config", publicConfig)
	router.Get("/api/v1/languages", publicLanguages(options.Config.SpeechLanguages))
	router.Get("/api/v1/plans", publicPlans(options.Config.Plans))
	router.Get("/api/v1/app-update", appUpdate(options.Config.AppUpdate))
	verification := options.Verification
	if verification == nil {
		verification = disabledPhoneVerificationService{}
	}
	// Retained for rollback wiring only; the email registration service is
	// never routed.
	registrationVerification := options.RegistrationVerification
	verificationAPI := api{verification: verification, now: now}
	router.Post("/api/v1/auth/phone-verifications", verificationAPI.phoneVerification)
	router.Post("/api/v1/auth/phone-verifications/confirm", verificationAPI.phoneVerification)
	// The email verification registration flow stays disabled at the routing
	// boundary even when a service is wired, so it can never bypass captcha
	// registration policy. Its handlers and persistence remain unrouted for
	// rollback. EMAIL_VERIFICATION_ENABLED no longer enables any route.
	router.Post("/api/v1/auth/registration-verifications", registrationVerificationUnavailable)
	router.Post("/api/v1/auth/registration-verifications/confirm", registrationVerificationUnavailable)
	if options.Store == nil {
		return router
	}
	service := auth.AuthorizationService{Store: options.Store, EntitlementLifecycle: options.Store, Tokens: options.Tokens, MaxConcurrentSessions: auth.TwoActiveTranslationSessionLimit, QuotaLimits: options.Config.QuotaLimits, RunningQuota: auth.NewQuotaPace()}
	api := api{store: options.Store, tokens: options.Tokens, authorizer: service, sessionAuthorizer: service, agentServiceToken: options.Config.AgentServiceToken, verification: verification, registrationVerification: registrationVerification, captcha: options.Captcha, historyCipher: options.HistoryCipher, logger: logger, now: now}
	if options.AppleSignIn != nil {
		api.apple = options.AppleSignIn
	}
	api.emailSignIn = options.EmailSignIn
	api.appStore = options.AppStore
	api.recordings = options.Recordings
	// Derived, so the limit needs no setting of its own.
	api.loginLimitKey = registrationRateLimitKey([]byte(options.Config.AccessSecret), "login-limit-key")
	api.recordingMaxBytes = options.Config.RecordingsMaxBytes
	api.recordingUserMaxBytes = options.Config.RecordingsUserMaxBytes
	// The internal Agent service boundary is mounted only when the deployment
	// configures the shared service token. It stays outside the public
	// /api/v1 surface, and the public reverse proxy must additionally be
	// configured never to route /internal/ paths.
	if options.Config.AgentServiceToken != "" {
		router.Group(func(r chi.Router) {
			r.Use(api.agentServiceAuth)
			r.Post(AgentInternalAuthorizePath, api.agentSessionAuthorize)
		})
	}
	router.Get("/api/v1/auth/captcha", api.captchaIssue)
	// These recovery routes stay outside authentication by design. A valid,
	// unconsumed offline challenge is the sole authorization factor.
	router.Get("/api/v1/admin/setup/status", api.adminSetupStatus)
	router.Post("/api/v1/admin/setup", api.adminSetup)
	router.Post("/api/v1/auth/register", api.register)
	router.Post("/api/v1/auth/login", api.login)
	router.Post("/api/v1/auth/apple", api.appleSignIn)
	router.Post("/api/v1/auth/email-codes", api.emailCodeRequest)
	router.Post("/api/v1/auth/email-codes/confirm", api.emailCodeConfirm)
	// Called by Apple; authenticity comes from the signed payload itself.
	router.Post("/api/v1/app-store/notifications", api.appStoreNotification)
	router.Post("/api/v1/auth/refresh", api.refresh)
	router.Group(func(r chi.Router) {
		r.Use(api.require)
		r.Post("/api/v1/auth/logout", api.logout)
		r.Get("/api/v1/users/me", api.me)
		r.Get("/api/v1/users/me/devices", api.devices)
		r.Delete("/api/v1/users/me/devices/{deviceID}", api.signOutDevice)
		r.Post("/api/v1/users/me/devices/sign-out-others", api.signOutOtherDevices)
		r.Get("/api/v1/account/overview", api.accountOverview)
		// Absent (404) until allowances are switched on; clients read that as
		// "no allowance".
		if len(options.Config.QuotaLimits) > 0 {
			r.Get("/api/v1/account/quota", api.accountQuota)
		}
		r.Get("/api/v1/account/usage", api.accountUsage)
		r.Get("/api/v1/account/usage/stats", api.accountUsageStats)
		r.Get("/api/v1/account/usage/sessions", api.accountUsageSessions)
		r.Get("/api/v1/account/identity", api.accountIdentityProfile)
		r.Patch("/api/v1/account/identity", api.accountIdentity)
		r.Get("/api/v1/account/storage", api.accountStorage)
		r.Get("/api/v1/account/preferences", api.preferences)
		r.Put("/api/v1/account/preferences", api.savePreferences)
		r.Delete("/api/v1/account", api.deleteAccount)
		r.Get("/api/v1/entitlements/current", api.entitlement)
		r.Post("/api/v1/redemptions", api.redeem)
		r.Post("/api/v1/purchases/apple", api.purchasesApple)
		r.Get("/api/v1/subscriptions/current", api.subscriptionCurrent)
		r.Post("/api/v1/translation-sessions", api.session)
		r.Get("/api/v1/translation-sessions", api.sessions)
		r.Post("/api/v1/translation-sessions/{sessionID}/end", api.sessionTerminal(false))
		r.Post("/api/v1/translation-sessions/{sessionID}/revoke", api.sessionTerminal(true))
		r.Post("/api/v1/usage-records", api.usage)
		r.Post("/api/v1/feedback", api.feedback)
		r.Post("/api/v1/feedback/consents", api.consent)
		r.Post("/api/v1/feedback/artifacts", api.artifact)
		r.Get("/api/v1/feedback/artifacts/{artifactID}", api.getArtifact)
		if options.Config.HistoryEnabled && options.HistoryCipher != nil {
			r.Post("/api/v1/history/sync/push", api.historyPush)
			r.Get("/api/v1/history/sync/pull", api.historyPull)
			r.Delete("/api/v1/history/sessions/{sessionID}", api.historyDelete)
			r.Patch("/api/v1/history/sessions/{sessionID}/title", api.historyTitle)
			if options.Config.RecordingsEnabled && options.Recordings != nil {
				r.Get("/api/v1/history/sessions/{sessionID}/recordings", api.recordingList)
				r.Put("/api/v1/history/sessions/{sessionID}/recordings/{recordingID}", api.recordingUpload)
				r.Get("/api/v1/history/sessions/{sessionID}/recordings/{recordingID}", api.recordingDownload)
				r.Delete("/api/v1/history/sessions/{sessionID}/recordings/{recordingID}", api.recordingDelete)
			}
		}
		r.Group(func(ad chi.Router) {
			ad.Use(api.admin)
			ad.Get("/api/v1/admin/users", api.users)
			ad.Post("/api/v1/admin/password", api.changeAdminPassword)
			ad.Get("/api/v1/admin/users/{userID}/entitlements", api.entitlementsAdmin)
			ad.Get("/api/v1/admin/users/{userID}/translation-sessions", api.sessionsAdmin)
			ad.Post("/api/v1/admin/users/{userID}/translation-sessions/{sessionID}/revoke", api.revokeTranslationSessionAdmin)
			ad.Get("/api/v1/admin/users/{userID}/usage-records", api.usageAdmin)
			ad.Post("/api/v1/admin/users/{userID}/disable", api.disableUser)
			ad.Post("/api/v1/admin/users/{userID}/entitlements", api.grantEntitlement)
			ad.Post("/api/v1/admin/users/{userID}/entitlements/{entitlementID}/revoke", api.revokeEntitlement)
			ad.Get("/api/v1/admin/code-batches", api.codeBatches)
			ad.Post("/api/v1/admin/code-batches", api.codeBatch)
			ad.Post("/api/v1/admin/code-batches/{batchID}/disable", api.disableCodeBatch)
			ad.Get("/api/v1/admin/audit-logs", api.auditLogs)
			ad.Get("/api/v1/admin/feedback", api.feedbackAdmin)
			if options.Config.HistoryEnabled && options.HistoryCipher != nil {
				ad.Get("/api/v1/admin/users/{userID}/history", api.adminHistory)
			}
		})
	})
	return router
}
