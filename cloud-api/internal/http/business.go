package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/dngmeng/cloud-api/internal/historycrypto"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const (
	maxBodyBytes int64 = 1 << 20
	// maxAdminPasswordBodyBytes bounds POST /api/v1/admin/password to 16 KiB;
	// the body carries two credentials and needs far less than the generic
	// 1 MiB envelope shared by the other JSON routes.
	maxAdminPasswordBodyBytes int64 = 16 << 10
)

type businessStore interface {
	domain.Store
	auth.AuthorizationStore
	auth.EntitlementLifecycleStore
	auth.ConcurrentTranslationSessionStore
	CreateSession(context.Context, domain.TranslationSession, time.Time) error
	UserAuthState(context.Context, uuid.UUID) (domain.UserAuthState, error)
	UserPasswordHash(context.Context, uuid.UUID) (string, error)
	ChangeAdminPassword(context.Context, domain.AdminPasswordChangeParams) error
	DisableUser(context.Context, uuid.UUID, uuid.UUID, time.Time) error
	GrantEntitlementByAdmin(context.Context, uuid.UUID, uuid.UUID, time.Time) (domain.Entitlement, error)
	RevokeEntitlementByAdmin(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, time.Time) error
	RevokeTranslationSessionByAdmin(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, time.Time) error
}
type authService interface {
	Register(context.Context, string, string, string, string, time.Time) (auth.RegistrationResult, error)
	ActiveEntitlement(context.Context, uuid.UUID, time.Time) (domain.Entitlement, error)
	CreateTranslationSessionWithLanguages(context.Context, uuid.UUID, string, string, string, time.Time) (auth.TranslationGrant, error)
	EndTranslationSession(context.Context, uuid.UUID, uuid.UUID, time.Time) error
	RevokeTranslationSession(context.Context, uuid.UUID, uuid.UUID, time.Time) error
	AccountQuota(context.Context, uuid.UUID, time.Time) (domain.AccountQuota, error)
}
type PhoneVerificationService interface {
	Verify(context.Context, string) error
}

type disabledPhoneVerificationService struct{}

func (disabledPhoneVerificationService) Verify(context.Context, string) error {
	return errVerificationNotEnabled
}

var errVerificationNotEnabled = errors.New("verification not enabled")

type api struct {
	store                    businessStore
	tokens                   auth.TokenIssuer
	authorizer               authService
	sessionAuthorizer        agentSessionAuthorizer
	agentServiceToken        string
	verification             PhoneVerificationService
	registrationVerification *auth.EmailRegistrationService
	captcha                  *auth.CaptchaService
	historyCipher            *historycrypto.Cipher
	apple                    appleIdentityVerifier
	emailSignIn              *auth.EmailSignInService
	appStore                 *AppStoreOptions
	recordings               *RecordingOptions
	recordingMaxBytes        int64
	recordingUserMaxBytes    int64
	loginLimitKey            []byte
	logger                   *slog.Logger
	now                      func() time.Time
}
type principalKey struct{}
type principal struct {
	id   uuid.UUID
	role domain.Role
}

type publicUserResponse struct {
	ID        uuid.UUID `json:"id"`
	Username  string    `json:"username"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

func publicUser(user domain.User) publicUserResponse {
	username := user.Username
	if username == "" {
		username = domain.LegacyUsername
	}
	return publicUserResponse{ID: user.ID, Username: username, Role: user.Role, CreatedAt: user.CreatedAt}
}

func current(r *http.Request) (principal, bool) {
	p, ok := r.Context().Value(principalKey{}).(principal)
	return p, ok
}
func (a api) require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, ok := bearer(r.Header.Values("Authorization"))
		if !ok {
			unauthorized(w, r)
			return
		}
		c, err := a.tokens.ParseAccessAt(raw, a.now())
		if err != nil {
			unauthorized(w, r)
			return
		}
		id, err := uuid.Parse(c.Subject)
		if err != nil || id == uuid.Nil {
			unauthorized(w, r)
			return
		}
		// The per-request state check covers both account disablement and a
		// stale auth version. A committed password change bumps the persisted
		// version, so every access token issued before it fails here on its
		// next request instead of surviving until natural expiry. Tokens issued
		// before the version column existed carry no claim and compare as 0.
		state, err := a.store.UserAuthState(r.Context(), id)
		if err != nil {
			credentialError(w, r, err)
			return
		}
		if state.Deleted || state.AuthVersion != c.AuthVersion {
			unauthorized(w, r)
			return
		}
		if !state.Enabled {
			domainError(w, r, domain.ErrAccountDisabled)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, principal{id: id, role: c.Role})))
	})
}
func (a api) admin(next http.Handler) http.Handler {
	return a.require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := current(r)
		if !p.role.IsAdmin() {
			writeError(w, r, http.StatusForbidden, "forbidden")
			return
		}
		next.ServeHTTP(w, r)
	}))
}
func bearer(v []string) (string, bool) {
	if len(v) != 1 {
		return "", false
	}
	parts := strings.Fields(v[0])
	return func() (string, bool) {
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || len(parts[1]) > 4096 {
			return "", false
		}
		return parts[1], true
	}()
}
func unauthorized(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="cloud-api"`)
	writeError(w, r, http.StatusUnauthorized, "unauthorized")
}
func decode(w http.ResponseWriter, r *http.Request, d any) error {
	return decodeLimit(w, r, d, maxBodyBytes)
}

// decodeLimit is decode with an explicit body ceiling for handlers whose
// payload should stay well below the generic 1 MiB envelope.
func decodeLimit(w http.ResponseWriter, r *http.Request, d any, limit int64) error {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return errors.New("content-type")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(d); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("multiple values")
	}
	return nil
}
func inputError(w http.ResponseWriter, r *http.Request) {
	writeError(w, r, http.StatusBadRequest, "invalid_request")
}

// credentialError answers 401 only when the credential itself was refused.
// Clients drop the login on a 401, so a store outage must stay a 500.
func credentialError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, domain.ErrAccountDisabled) {
		domainError(w, r, err)
		return
	}
	if errors.Is(err, domain.ErrUnauthorized) || errors.Is(err, domain.ErrInvalid) || errors.Is(err, domain.ErrNotFound) {
		unauthorized(w, r)
		return
	}
	internalError(w, r, err)
}
func domainError(w http.ResponseWriter, r *http.Request, err error) {
	switch status, code := domainErrorCode(err); status {
	case http.StatusInternalServerError:
		internalError(w, r, err)
	case http.StatusUnauthorized:
		unauthorized(w, r)
	default:
		writeError(w, r, status, code)
	}
}

func domainErrorCode(err error) (int, string) {
	switch {
	case errors.Is(err, domain.ErrInvalid):
		return http.StatusBadRequest, "invalid_request"
	case errors.Is(err, domain.ErrUnauthorized):
		return http.StatusUnauthorized, "unauthorized"
	case errors.Is(err, domain.ErrNoEntitlement):
		return http.StatusForbidden, "no_entitlement"
	case errors.Is(err, domain.ErrQuotaExhausted):
		return http.StatusForbidden, "quota_exhausted"
	case errors.Is(err, domain.ErrAccountDisabled):
		return http.StatusForbidden, "account_disabled"
	case errors.Is(err, domain.ErrForbidden):
		return http.StatusForbidden, "forbidden"
	case errors.Is(err, domain.ErrNotFound):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, domain.ErrConflict):
		return http.StatusConflict, "conflict"
	case errors.Is(err, domain.ErrHistoryLimitExceeded):
		return http.StatusConflict, "history_limit_exceeded"
	default:
		return http.StatusInternalServerError, "internal_error"
	}
}

// registrationVerificationUnavailable is the stable migration boundary for
// the email verification registration endpoints. They are unroutable by
// policy: captcha registration is the only registration path.
func registrationVerificationUnavailable(w http.ResponseWriter, r *http.Request) {
	writeError(w, r, http.StatusServiceUnavailable, "registration_verification_not_enabled")
}

// adminSetupStatus and adminSetup are deliberately unauthenticated recovery
// endpoints. Availability is entirely challenge-driven, never admin-count driven.
func (a api) adminSetupStatus(w http.ResponseWriter, r *http.Request) {
	enabled, err := a.store.AdminSetupEnabled(r.Context(), a.now().UTC())
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": enabled})
}

func (a api) adminSetup(w http.ResponseWriter, r *http.Request) {
	// Do not log from this handler: its body carries an offline recovery token
	// and a password. AccessLog intentionally records metadata only.
	var x struct {
		SetupToken string `json:"setup_token"`
		Username   string `json:"username"`
		Email      string `json:"email"`
		Password   string `json:"password"`
	}
	if decode(w, r, &x) != nil {
		inputError(w, r)
		return
	}
	if _, err := domain.ParseRefreshToken(x.SetupToken); err != nil {
		inputError(w, r)
		return
	}
	input, err := domain.ParseRegistrationVerificationInput(x.Username, x.Email, x.Password)
	if err != nil {
		inputError(w, r)
		return
	}
	// Check availability before the deliberately expensive password hash so
	// unauthenticated traffic cannot force bcrypt work while no challenge can
	// be redeemed anyway. The 403 matches the post-hash failure on purpose.
	enabled, err := a.store.AdminSetupEnabled(r.Context(), a.now().UTC())
	if err != nil {
		internalError(w, r, err)
		return
	}
	if !enabled {
		writeError(w, r, http.StatusForbidden, "setup_unavailable")
		return
	}
	passwordHash, err := auth.HashPassword(input.Password.String())
	if err != nil {
		internalError(w, r, err)
		return
	}
	_, err = a.store.CompleteAdminSetup(r.Context(), domain.AdminSetupParams{
		TokenHash: auth.HashSecret(x.SetupToken), Username: input.Username.String(), Email: input.Email.String(), PasswordHash: passwordHash, Now: a.now().UTC(),
	})
	if errors.Is(err, domain.ErrSetupUnavailable) || errors.Is(err, domain.ErrConflict) {
		writeError(w, r, http.StatusForbidden, "setup_unavailable")
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"status": "configured"})
}

func (a api) warnCaptcha(r *http.Request, stage string) {
	if a.logger != nil {
		// Only bounded metadata: never the challenge images, target
		// coordinate, captcha id, password, or email.
		a.logger.Warn("captcha registration did not complete", "request_id", RequestIDFromContext(r.Context()), "stage", stage)
	}
}

// rateLimitedRetryAfter derives the Retry-After header from the rejected
// window's remaining seconds when the store reports them, and otherwise falls
// back to the historical conservative default.
func rateLimitedRetryAfter(err error) string {
	var limited domain.RateLimitedError
	if errors.As(err, &limited) && limited.RetryAfterSeconds >= 1 {
		return strconv.Itoa(limited.RetryAfterSeconds)
	}
	return "60"
}

func writeRateLimited(w http.ResponseWriter, r *http.Request, err error) {
	w.Header().Set("Retry-After", rateLimitedRetryAfter(err))
	writeError(w, r, http.StatusTooManyRequests, "rate_limited")
}

func (a api) captchaIssue(w http.ResponseWriter, r *http.Request) {
	if a.captcha == nil {
		writeError(w, r, http.StatusServiceUnavailable, "captcha_not_enabled")
		return
	}
	clientIP := trustedClientIP(r)
	if !clientIP.IsValid() {
		inputError(w, r)
		return
	}
	// The issue window is charged in its own committed transaction before any
	// challenge material is produced, so internal failures cannot dodge it.
	if err := a.store.ChargeCaptchaIssueWindow(r.Context(), registrationRateLimitKey(a.captcha.RateLimitKeySecret, "captcha:issue:"+domain.ClientNetwork(clientIP)), a.now().UTC()); err != nil {
		if errors.Is(err, domain.ErrRateLimited) {
			writeRateLimited(w, r, err)
			return
		}
		a.warnCaptcha(r, "rate_limit")
		internalError(w, r, err)
		return
	}
	draft, err := a.captcha.Issue()
	if err != nil {
		a.warnCaptcha(r, "issue")
		internalError(w, r, err)
		return
	}
	captcha, err := a.store.CreateRegistrationCaptcha(r.Context(), domain.CreateRegistrationCaptchaParams{
		AnswerHash: draft.AnswerHash,
		AnswerSalt: draft.AnswerSalt,
		Now:        a.now().UTC(),
		ExpiresAt:  draft.ExpiresAt,
	})
	if err != nil {
		a.warnCaptcha(r, "storage")
		internalError(w, r, err)
		return
	}
	// The Android-native contract: both rendered images arrive as standard
	// base64 payloads with explicit MIME types, pixel sizes, the tile's start
	// position, and the server tolerance, so a client renders the challenge
	// from this one JSON document without any JavaScript or extra requests.
	// The hidden target coordinate is never part of the response.
	writeJSON(w, http.StatusOK, map[string]any{
		"captcha_id":   captcha.ID,
		"expires_in":   int(auth.CaptchaTTL.Seconds()),
		"tolerance_px": auth.CaptchaTolerance,
		"challenge": map[string]any{
			"image_base64": base64.StdEncoding.EncodeToString(draft.MasterImage),
			"image_type":   "image/jpeg",
			"width":        draft.MasterWidth,
			"height":       draft.MasterHeight,
		},
		"tile": map[string]any{
			"image_base64": base64.StdEncoding.EncodeToString(draft.TileImage),
			"image_type":   "image/png",
			"width":        draft.TileWidth,
			"height":       draft.TileHeight,
			"start_x":      draft.TileStartX,
			"start_y":      draft.TileStartY,
		},
	})
}

func (a api) register(w http.ResponseWriter, r *http.Request) {
	var x struct {
		Username  string `json:"username"`
		Email     string `json:"email"`
		Password  string `json:"password"`
		CaptchaID string `json:"captcha_id"`
		// CaptchaX is the submitted final tile position in challenge pixels;
		// a pointer distinguishes a missing field from the valid value 0.
		CaptchaX *int `json:"captcha_x"`
	}
	if decode(w, r, &x) != nil || x.Username == "" || x.Email == "" || x.Password == "" || x.CaptchaID == "" || x.CaptchaX == nil {
		inputError(w, r)
		return
	}
	if !auth.ValidCaptchaCoordinate(*x.CaptchaX) {
		inputError(w, r)
		return
	}
	captchaX := *x.CaptchaX
	input, err := domain.ParseRegistrationVerificationInput(x.Username, x.Email, x.Password)
	if err != nil {
		inputError(w, r)
		return
	}
	captchaID, err := uuid.Parse(x.CaptchaID)
	if err != nil || captchaID == uuid.Nil || captchaID.String() != x.CaptchaID {
		inputError(w, r)
		return
	}
	if a.captcha == nil {
		writeError(w, r, http.StatusServiceUnavailable, "captcha_not_enabled")
		return
	}
	clientIP := trustedClientIP(r)
	if !clientIP.IsValid() {
		inputError(w, r)
		return
	}
	now := a.now().UTC()
	// Order is a security contract: the cheap committed per trusted client IP
	// registration window first (charged for every validly formatted request
	// regardless of the registration outcome), then the one-time captcha
	// reservation, and only afterwards the expensive Argon2id password hash.
	if err := a.store.ChargeCaptchaRegisterWindow(r.Context(), registrationRateLimitKey(a.captcha.RateLimitKeySecret, "captcha:register:"+domain.ClientNetwork(clientIP)), now); err != nil {
		if errors.Is(err, domain.ErrRateLimited) {
			writeRateLimited(w, r, err)
			return
		}
		a.warnCaptcha(r, "rate_limit")
		internalError(w, r, err)
		return
	}
	if err := a.store.ReserveRegistrationCaptcha(r.Context(), domain.ReserveRegistrationCaptchaParams{
		CaptchaID:    captchaID,
		CaptchaX:     captchaX,
		AnswerPepper: a.captcha.AnswerPepper,
		Now:          now,
	}); err != nil {
		switch {
		case errors.Is(err, domain.ErrCaptchaFailed):
			writeError(w, r, http.StatusBadRequest, "captcha_failed")
		case errors.Is(err, domain.ErrInvalid):
			inputError(w, r)
		default:
			a.warnCaptcha(r, "reserve")
			internalError(w, r, err)
		}
		return
	}
	passwordHash, err := auth.HashPassword(input.Password.String())
	if err != nil {
		inputError(w, r)
		return
	}
	user, trial, err := a.store.RegisterWithCaptcha(r.Context(), domain.RegisterWithCaptchaParams{
		Username:     input.Username.String(),
		Email:        input.Email.String(),
		PasswordHash: passwordHash,
		CaptchaID:    captchaID,
		CaptchaX:     captchaX,
		AnswerPepper: a.captcha.AnswerPepper,
		Now:          now,
	})
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrCaptchaFailed):
			writeError(w, r, http.StatusBadRequest, "captcha_failed")
		case errors.Is(err, domain.ErrRateLimited):
			writeRateLimited(w, r, err)
		case errors.Is(err, domain.ErrInvalid):
			inputError(w, r)
		case errors.Is(err, domain.ErrConflict):
			domainError(w, r, err)
		default:
			a.warnCaptcha(r, "storage")
			internalError(w, r, err)
		}
		return
	}
	a.writeRegistrationCreated(w, r, user, trial)
}

func (a api) writeRegistrationCreated(w http.ResponseWriter, r *http.Request, user domain.User, trial domain.Entitlement) {
	access, err := a.tokens.AccessTokenVersioned(user.ID, user.Role, user.AuthVersion, 15*time.Minute, a.now())
	if err != nil {
		internalError(w, r, err)
		return
	}
	refresh, err := (auth.RefreshManager{Store: a.store}).Issue(r.Context(), user.ID, domain.RefreshTTLFor(user.Role), a.now())
	if err != nil {
		domainError(w, r, err)
		return
	}
	a.recordDevice(r, user.ID, refresh.Token.FamilyID, a.now())
	writeJSON(w, http.StatusCreated, map[string]any{
		"user": publicUser(user), "trial_entitlement": trial,
		"access_token": access, "refresh_token": refresh.Plaintext, "token_type": "Bearer", "expires_in": 900,
	})
}

func trustedClientIP(r *http.Request) netip.Addr {
	remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	remoteIP, err := netip.ParseAddr(remoteHost)
	if err != nil {
		return netip.Addr{}
	}
	if remoteIP.IsLoopback() {
		forwarded := r.Header.Values("X-Forwarded-For")
		if len(forwarded) == 1 && strings.TrimSpace(forwarded[0]) == forwarded[0] && !strings.Contains(forwarded[0], ",") {
			if clientIP, err := netip.ParseAddr(forwarded[0]); err == nil && clientIP.IsValid() {
				return clientIP.Unmap()
			}
		}
	}
	return remoteIP.Unmap()
}

func (a api) registrationVerificationRequest(w http.ResponseWriter, r *http.Request) {
	var x struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if decode(w, r, &x) != nil || x.Username == "" || x.Email == "" || x.Password == "" {
		inputError(w, r)
		return
	}
	service := a.registrationVerification
	if service == nil {
		writeError(w, r, http.StatusServiceUnavailable, "registration_verification_not_enabled")
		return
	}
	result, err := a.requestRegistrationVerification(r.Context(), service, auth.RegistrationVerificationRequest{Username: x.Username, Email: x.Email, Password: x.Password, ClientIP: trustedClientIP(r)})
	if err == nil {
		writeJSON(w, http.StatusAccepted, map[string]int{"retry_after_seconds": result.RetryAfterSeconds})
		return
	}
	if errors.Is(err, domain.ErrInvalid) {
		inputError(w, r)
		return
	}
	if a.logger != nil {
		a.logger.Warn("registration verification request did not complete", "request_id", RequestIDFromContext(r.Context()), "reason", registrationVerificationReason(err))
	}
	writeJSON(w, http.StatusAccepted, map[string]int{"retry_after_seconds": int(auth.RegistrationVerificationResendDelay.Seconds())})
}

func (a api) requestRegistrationVerification(ctx context.Context, service *auth.EmailRegistrationService, request auth.RegistrationVerificationRequest) (auth.RegistrationVerificationResult, error) {
	configured := *service
	configured.Clock = a.now
	configured.WriteVerification = func(ctx context.Context, draft auth.RegistrationVerificationDraft) (uuid.UUID, error) {
		verification, err := a.store.RequestRegistrationVerification(ctx, domain.CreateRegistrationVerificationParams{
			Username: draft.Username, Email: draft.Email, PasswordHash: draft.PasswordHash, CodeHash: draft.CodeHash, CodeSalt: draft.Salt,
			EmailRateLimitKey: registrationRateLimitKey(configured.RateLimitKeySecret, "email:"+draft.Email), IPRateLimitKey: registrationRateLimitKey(configured.RateLimitKeySecret, "ip:"+domain.ClientNetwork(request.ClientIP)),
			Now: a.now().UTC(), ExpiresAt: draft.ExpiresAt,
		})
		return verification.ReservationID, err
	}
	configured.InvalidateVerification = func(ctx context.Context, reservationID uuid.UUID, email string, now time.Time) error {
		return a.store.InvalidateRegistrationVerification(ctx, domain.InvalidateRegistrationVerificationParams{ReservationID: reservationID, Email: email, Now: now})
	}
	return configured.RequestVerification(ctx, request)
}

func (a api) confirmRegistrationVerification(ctx context.Context, service *auth.EmailRegistrationService, confirmation auth.RegistrationVerificationConfirmation) (domain.RegisterParams, error) {
	email, err := domain.ParseEmail(confirmation.Email)
	if err != nil {
		return domain.RegisterParams{}, auth.ErrRegistrationVerificationFailed
	}
	code, err := auth.ParseRegistrationVerificationCode(confirmation.Code)
	if err != nil {
		return domain.RegisterParams{}, auth.ErrRegistrationVerificationFailed
	}
	return a.store.ConfirmRegistrationVerification(ctx, domain.ConfirmRegistrationVerificationParams{Email: email.String(), Code: code, CodePepper: service.CodePepper, EmailRateLimitKey: registrationRateLimitKey(service.RateLimitKeySecret, "email:"+email.String()), Now: a.now().UTC()})
}

func registrationRateLimitKey(secret []byte, value string) []byte {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(value))
	return mac.Sum(nil)
}

func registrationVerificationReason(err error) string {
	switch {
	case errors.Is(err, domain.ErrConflict):
		return "conflict"
	case errors.Is(err, domain.ErrRegistrationVerificationFailed):
		return "limited"
	default:
		return "delivery_or_storage"
	}
}

func (a api) registrationVerificationConfirm(w http.ResponseWriter, r *http.Request) {
	var x struct {
		Email string `json:"email"`
		Code  string `json:"code"`
	}
	if decode(w, r, &x) != nil || x.Email == "" || x.Code == "" {
		inputError(w, r)
		return
	}
	service := a.registrationVerification
	if service == nil {
		writeError(w, r, http.StatusServiceUnavailable, "registration_verification_not_enabled")
		return
	}
	registration, err := a.confirmRegistrationVerification(r.Context(), service, auth.RegistrationVerificationConfirmation{Email: x.Email, Code: x.Code})
	if err != nil {
		if errors.Is(err, domain.ErrConflict) {
			domainError(w, r, err)
			return
		}
		writeError(w, r, http.StatusBadRequest, "verification_failed")
		return
	}
	user, _, err := a.store.UserByEmail(r.Context(), registration.Email)
	if err != nil {
		internalError(w, r, err)
		return
	}
	trial, err := a.store.ActiveEntitlement(r.Context(), user.ID, a.now())
	if err != nil {
		internalError(w, r, err)
		return
	}
	a.writeRegistrationCreated(w, r, user, trial)
}
func invalidCredentials(w http.ResponseWriter, r *http.Request) {
	writeError(w, r, http.StatusUnauthorized, "invalid_credentials")
}
func (a api) login(w http.ResponseWriter, r *http.Request) {
	var x struct {
		Identifier string `json:"identifier"`
		Password   string `json:"password"`
	}
	if decode(w, r, &x) != nil {
		inputError(w, r)
		return
	}
	identifier, e := domain.ParseLoginIdentifier(x.Identifier)
	if e != nil {
		logReason(w, "no_such_name")
		invalidCredentials(w, r)
		return
	}
	var u domain.User
	var hash string
	switch identifier.Kind {
	case domain.LoginIdentifierPhone:
		u, hash, e = a.store.UserByPhone(r.Context(), identifier.Value)
	case domain.LoginIdentifierEmail:
		u, hash, e = a.store.UserByEmail(r.Context(), identifier.Value)
	case domain.LoginIdentifierUsername:
		u, hash, e = a.store.UserByUsername(r.Context(), identifier.Value)
	default:
		e = domain.ErrNotFound
	}
	account := u.ID.String()
	if errors.Is(e, domain.ErrNotFound) {
		u, hash, account = domain.User{}, "", "absent:"+identifier.Value
	} else if e != nil {
		internalError(w, r, e)
		return
	}
	attempt := a.loginAttempt(r, account)
	if err := a.store.ReserveLoginAttempt(r.Context(), attempt, a.now().UTC()); err != nil {
		if errors.Is(err, domain.ErrRateLimited) {
			writeRateLimited(w, r, err)
			return
		}
		internalError(w, r, err)
		return
	}
	ok, e := auth.VerifyLoginPassword(r.Context(), hash, x.Password)
	if e != nil {
		internalError(w, r, e)
		return
	}
	if !ok {
		reason := "wrong_password"
		if hash == "" {
			reason = "no_account"
		}
		logReason(w, reason)
		invalidCredentials(w, r)
		return
	}
	a.releaseLoginAttempt(r, attempt)
	// Only the account's own password gets this far, so naming the reason
	// tells a stranger nothing.
	if u.DisabledAt != nil {
		domainError(w, r, domain.ErrAccountDisabled)
		return
	}
	a.issueTokens(w, r, u)
}
func (a api) phoneVerification(w http.ResponseWriter, r *http.Request) {
	var x struct {
		Phone string `json:"phone"`
	}
	if decode(w, r, &x) != nil {
		inputError(w, r)
		return
	}
	phone, err := domain.ParsePhone(x.Phone)
	if err != nil {
		inputError(w, r)
		return
	}
	service := a.verification
	if service == nil {
		service = disabledPhoneVerificationService{}
	}
	if err := service.Verify(r.Context(), phone.String()); errors.Is(err, errVerificationNotEnabled) {
		writeError(w, r, http.StatusServiceUnavailable, "verification_not_enabled")
		return
	}
	internalError(w, r, err)
}
func (a api) issueTokens(w http.ResponseWriter, r *http.Request, u domain.User) {
	a.issueTokensWith(w, r, u, nil)
}

// issueTokensWith issues the standard token pair and merges extra fields into
// the response body (used by Sign in with Apple for "created").
func (a api) issueTokensWith(w http.ResponseWriter, r *http.Request, u domain.User, extra map[string]any) {
	now := a.now()
	access, e := a.tokens.AccessTokenVersioned(u.ID, u.Role, u.AuthVersion, 15*time.Minute, now)
	if e != nil {
		internalError(w, r, e)
		return
	}
	refresh, e := (auth.RefreshManager{Store: a.store}).Issue(r.Context(), u.ID, domain.RefreshTTLFor(u.Role), now)
	if e != nil {
		domainError(w, r, e)
		return
	}
	a.recordDevice(r, u.ID, refresh.Token.FamilyID, now)
	body := map[string]any{"access_token": access, "refresh_token": refresh.Plaintext, "token_type": "Bearer", "expires_in": 900}
	for key, value := range extra {
		body[key] = value
	}
	writeJSON(w, 200, body)
}
func (a api) refresh(w http.ResponseWriter, r *http.Request) {
	var x struct {
		RefreshToken string `json:"refresh_token"`
	}
	if decode(w, r, &x) != nil {
		inputError(w, r)
		return
	}
	issue, e := (auth.RefreshManager{Store: a.store}).Rotate(r.Context(), x.RefreshToken, domain.RefreshTTL, a.now())
	if e != nil {
		credentialError(w, r, e)
		return
	}
	u, e := a.store.UserByID(r.Context(), issue.Token.UserID)
	if e != nil {
		credentialError(w, r, e)
		return
	}
	access, e := a.tokens.AccessTokenVersioned(u.ID, u.Role, u.AuthVersion, 15*time.Minute, a.now())
	if e != nil {
		internalError(w, r, e)
		return
	}
	a.recordDevice(r, u.ID, issue.Token.FamilyID, a.now())
	writeJSON(w, 200, map[string]any{"access_token": access, "refresh_token": issue.Plaintext, "token_type": "Bearer", "expires_in": 900})
}
func (a api) logout(w http.ResponseWriter, r *http.Request) {
	var x struct {
		RefreshToken string `json:"refresh_token"`
	}
	if decode(w, r, &x) != nil {
		inputError(w, r)
		return
	}
	if _, e := domain.ParseRefreshToken(x.RefreshToken); e != nil {
		inputError(w, r)
		return
	}
	if e := (auth.RefreshManager{Store: a.store}).Revoke(r.Context(), x.RefreshToken, a.now()); e != nil {
		internalError(w, r, e)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (a api) me(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	u, e := a.store.UserByID(r.Context(), p.id)
	if e != nil {
		domainError(w, r, e)
		return
	}
	writeJSON(w, 200, publicUser(u))
}
func (a api) devices(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	v, e := a.store.ListDevices(r.Context(), p.id)
	if e != nil {
		domainError(w, r, e)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": v})
}

// requestDevice reads the X-LiveTrans-* headers; ok is false without them.
func requestDevice(r *http.Request) (domain.DeviceInfo, bool) {
	return domain.ParseDeviceInfo(r.Header.Get(domain.HeaderInstallID), r.Header.Get(domain.HeaderPlatform),
		r.Header.Get(domain.HeaderDeviceModel), r.Header.Get(domain.HeaderAppVersion), r.Header.Get(domain.HeaderVirtual))
}

// recordDevice links a freshly issued or rotated refresh token family to the
// device named in the headers. Signing in never fails because of it: a client
// without the headers, or a failed write, only leaves the device unlisted.
func (a api) recordDevice(r *http.Request, user, family uuid.UUID, now time.Time) {
	device, ok := requestDevice(r)
	if !ok {
		return
	}
	if err := a.store.RecordDevice(r.Context(), user, family, device, now); err != nil {
		slog.WarnContext(r.Context(), "record device failed", "error", err)
	}
}

// signOutDevice signs one of the caller's devices out remotely.
func (a api) signOutDevice(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	device, err := uuid.Parse(chi.URLParam(r, "deviceID"))
	if err != nil {
		inputError(w, r)
		return
	}
	if e := a.store.SignOutDevice(r.Context(), p.id, device, a.now()); e != nil {
		domainError(w, r, e)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// signOutOtherDevices keeps the calling device (its refresh token and the
// install id header) and signs out every other device.
func (a api) signOutOtherDevices(w http.ResponseWriter, r *http.Request) {
	var x struct {
		RefreshToken string `json:"refresh_token"`
	}
	device, ok := requestDevice(r)
	if decode(w, r, &x) != nil || !ok {
		inputError(w, r)
		return
	}
	token, err := domain.ParseRefreshToken(x.RefreshToken)
	if err != nil {
		inputError(w, r)
		return
	}
	p, _ := current(r)
	if e := a.store.SignOutOtherDevices(r.Context(), p.id, auth.HashSecret(token.String()), device.InstallID, a.now()); e != nil {
		domainError(w, r, e)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type accountEntitlementResponse struct {
	Kind             string    `json:"kind,omitempty"`
	StartsAt         time.Time `json:"starts_at,omitempty"`
	PeriodStartsAt   time.Time `json:"period_starts_at,omitempty"`
	ExpiresAt        time.Time `json:"expires_at,omitempty"`
	Active           bool      `json:"active"`
	RemainingSeconds int64     `json:"remaining_seconds"`
}

type accountUsageSummaryResponse struct {
	AudioSeconds int        `json:"audio_seconds"`
	SessionCount int        `json:"session_count"`
	LastUsedAt   *time.Time `json:"last_used_at"`
}

func (a api) accountOverview(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	value, err := a.store.AccountOverview(r.Context(), p.id, a.now())
	if err != nil {
		domainError(w, r, err)
		return
	}
	response := struct {
		Username    string                      `json:"username"`
		Entitlement accountEntitlementResponse  `json:"entitlement"`
		Usage       accountUsageSummaryResponse `json:"usage"`
	}{Username: publicUser(value.User).Username, Usage: accountUsageSummaryResponse{AudioSeconds: value.Usage.AudioSeconds, SessionCount: value.Usage.SessionCount, LastUsedAt: value.Usage.LastUsedAt}}
	if value.Entitlement != nil {
		response.Entitlement.Kind = value.Entitlement.Kind
		response.Entitlement.StartsAt = value.Entitlement.StartsAt
		response.Entitlement.PeriodStartsAt = value.PeriodStartsAt
		if response.Entitlement.PeriodStartsAt.IsZero() {
			response.Entitlement.PeriodStartsAt = value.Entitlement.StartsAt
		}
		response.Entitlement.ExpiresAt = value.Entitlement.ExpiresAt
		response.Entitlement.Active = value.Entitlement.ActiveAt(a.now())
		if response.Entitlement.Active {
			response.Entitlement.RemainingSeconds = int64(value.Entitlement.ExpiresAt.Sub(a.now()).Seconds())
		}
	}
	writeJSON(w, http.StatusOK, response)
}

// accountQuota answers GET /api/v1/account/quota. The totals are left out when
// the plan has no limit. credits_* repeats the same seconds for app builds
// released before seconds_* existed; they only turn the pair into a percentage.
func (a api) accountQuota(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	quota, err := a.authorizer.AccountQuota(r.Context(), p.id, a.now())
	if err != nil {
		domainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Plan         string    `json:"plan"`
		PeriodStart  time.Time `json:"period_start"`
		PeriodEnd    time.Time `json:"period_end"`
		SecondsTotal int64     `json:"seconds_total,omitempty"`
		SecondsUsed  int64     `json:"seconds_used"`
		CreditsTotal int64     `json:"credits_total,omitempty"`
		CreditsUsed  int64     `json:"credits_used"`
	}{quota.Plan, quota.PeriodStart, quota.PeriodEnd, quota.SecondsTotal, quota.SecondsUsed, quota.SecondsTotal, quota.SecondsUsed})
}

func accountPage(r *http.Request) (int, int, error) {
	limitText, offsetText := r.URL.Query().Get("limit"), r.URL.Query().Get("offset")
	if limitText == "" || offsetText == "" {
		return 0, 0, domain.ErrInvalid
	}
	limit, err := strconv.Atoi(limitText)
	if err != nil || limit < 1 || limit > 50 {
		return 0, 0, domain.ErrInvalid
	}
	offset, err := strconv.Atoi(offsetText)
	if err != nil || offset < 0 {
		return 0, 0, domain.ErrInvalid
	}
	return limit, offset, nil
}

func (a api) accountUsage(w http.ResponseWriter, r *http.Request) {
	limit, offset, err := accountPage(r)
	if err != nil {
		inputError(w, r)
		return
	}
	p, _ := current(r)
	items, err := a.store.ListAccountUsage(r.Context(), p.id, limit, offset)
	if err != nil {
		domainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"usage": items})
}

// accountUsageStats summarizes the caller's billed sessions per local day,
// local start hour and language pair:
// GET /api/v1/account/usage/stats?days=1..371[&tz=<IANA zone>][&end=YYYY-MM-DD].
// tz defaults to UTC; end (a local date, not after today) defaults to today,
// so a client pages back through weeks or months by moving end.
func (a api) accountUsageStats(w http.ResponseWriter, r *http.Request) {
	days, err := strconv.Atoi(r.URL.Query().Get("days"))
	if err != nil || days < 1 || days > domain.MaxUsageStatsDays {
		inputError(w, r)
		return
	}
	location, err := usageTimeZone(r)
	if err != nil {
		inputError(w, r)
		return
	}
	now := a.now()
	end := now
	if text := r.URL.Query().Get("end"); text != "" {
		if end, err = usageDate(text, location, now); err != nil {
			inputError(w, r)
			return
		}
	}
	// previous_days asks for the totals of the comparison window that ends the
	// day before this one starts; both windows are read in one query.
	previousDays := 0
	if text := r.URL.Query().Get("previous_days"); text != "" {
		if previousDays, err = strconv.Atoi(text); err != nil || previousDays < 1 || previousDays > domain.MaxUsageStatsDays {
			inputError(w, r)
			return
		}
	}
	p, _ := current(r)
	since, until, _ := domain.UsageStatsWindow(end, location, days)
	from, previousEnd := since, time.Time{}
	if previousDays > 0 {
		previousEnd = domain.LocalDay(since.Year(), since.Month(), since.Day()-1, location)
		from, _, _ = domain.UsageStatsWindow(previousEnd, location, previousDays)
	}
	sessions, err := a.store.ListUsageStatsSessions(r.Context(), p.id, from, until, domain.MaxUsageStatsSessions+1)
	if err != nil {
		domainError(w, r, err)
		return
	}
	truncated := len(sessions) > domain.MaxUsageStatsSessions
	if truncated {
		sessions = sessions[:domain.MaxUsageStatsSessions]
	}
	stats := domain.SummarizeUsage(sessions, end, location, days, truncated)
	if previousDays > 0 {
		previous := domain.SummarizePreviousUsage(sessions, previousEnd, location, previousDays)
		stats.Previous = &previous
	}
	writeJSON(w, http.StatusOK, stats)
}

// usageTimeZone reads the optional tz parameter; it defaults to UTC.
func usageTimeZone(r *http.Request) (*time.Location, error) {
	name := r.URL.Query().Get("tz")
	if name == "" {
		return time.UTC, nil
	}
	// "Local" would mean the server's zone, not the caller's.
	if name == "Local" || len(name) > 64 {
		return nil, domain.ErrInvalid
	}
	return time.LoadLocation(name)
}

// usageDate parses a local calendar date that is not after today.
func usageDate(text string, location *time.Location, now time.Time) (time.Time, error) {
	date, err := time.Parse(time.DateOnly, text)
	if err != nil {
		return time.Time{}, domain.ErrInvalid
	}
	start := domain.LocalDay(date.Year(), date.Month(), date.Day(), location)
	if start.After(now) {
		return time.Time{}, domain.ErrInvalid
	}
	return start, nil
}

// accountUsageSessions lists the caller's billed sessions between two local
// dates, optionally for one language pair, newest first:
// GET /api/v1/account/usage/sessions?from=YYYY-MM-DD&to=YYYY-MM-DD[&tz=][&source_language=&target_language=][&limit=1..500].
// It backs the session times on a language pair's detail page.
func (a api) accountUsageSessions(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	location, err := usageTimeZone(r)
	if err != nil {
		inputError(w, r)
		return
	}
	now := a.now()
	from, fromErr := usageDate(query.Get("from"), location, now)
	to, toErr := usageDate(query.Get("to"), location, now)
	// The range is compared in calendar days: across a daylight saving change
	// a day is 23 or 25 hours, so counting hours let a 32-day range through.
	if fromErr != nil || toErr != nil || to.Before(from) || !to.Before(domain.LocalDay(from.Year(), from.Month(), from.Day()+domain.MaxUsageSessionsDays, location)) {
		inputError(w, r)
		return
	}
	source, target, err := domain.ParseSessionLanguages(query.Get("source_language"), query.Get("target_language"))
	if err != nil {
		inputError(w, r)
		return
	}
	limit := 200
	if text := query.Get("limit"); text != "" {
		if limit, err = strconv.Atoi(text); err != nil || limit < 1 || limit > domain.MaxUsageSessionsLimit {
			inputError(w, r)
			return
		}
	}
	p, _ := current(r)
	sessions, err := a.store.ListUsageSessions(r.Context(), p.id, domain.UsageSessionsFilter{
		Since: from, Until: domain.LocalDay(to.Year(), to.Month(), to.Day()+1, location), SourceLanguage: source, TargetLanguage: target, Limit: limit + 1,
	})
	if err != nil {
		domainError(w, r, err)
		return
	}
	truncated := len(sessions) > limit
	if truncated {
		sessions = sessions[:limit]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"time_zone": location.String(), "from": from.Format(time.DateOnly), "to": to.Format(time.DateOnly),
		"sessions": sessions, "truncated": truncated,
	})
}

func (a api) accountIdentityProfile(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	profile, err := a.store.AccountIdentity(r.Context(), p.id)
	if err != nil {
		domainError(w, r, err)
		return
	}
	response := struct {
		Username      string `json:"username"`
		Email         string `json:"email"`
		MaskedPhone   string `json:"masked_phone,omitempty"`
		EmailVerified bool   `json:"email_verified"`
		AppleLinked   bool   `json:"apple_linked"`
	}{Username: profile.Username, Email: profile.Email, MaskedPhone: profile.MaskedPhone, EmailVerified: profile.EmailVerified, AppleLinked: profile.AppleLinked}
	writeJSON(w, http.StatusOK, response)
}

// passwordWasRight tells from UpdateIdentity's answer whether it got past the
// password: these refusals come after it.
func passwordWasRight(err error) bool {
	return err == nil || errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrEmailCodeInvalid)
}

// accountIdentity handles PATCH /api/v1/account/identity. The change needs
// exactly one confirmation: the current password, a new Sign in with Apple
// token of the linked Apple account, or a code sent to the current address.
// The last two are for accounts that never had a password.
func (a api) accountIdentity(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Username           string `json:"username"`
		Email              string `json:"email"`
		Phone              string `json:"phone"`
		CurrentPassword    string `json:"current_password"`
		AppleIdentityToken string `json:"apple_identity_token"`
		AppleNonce         string `json:"apple_nonce"`
		EmailCode          string `json:"email_code"`
		NewEmailCode       string `json:"new_email_code"`
	}
	if decode(w, r, &request) != nil || request.Username == "" {
		inputError(w, r)
		return
	}
	confirmations := 0
	for _, value := range []string{request.CurrentPassword, request.AppleIdentityToken, request.EmailCode} {
		if value != "" {
			confirmations++
		}
	}
	if confirmations != 1 || (request.AppleIdentityToken == "") != (request.AppleNonce == "") ||
		len(request.AppleIdentityToken) > maxAppleIdentityTokenBytes || len(request.AppleNonce) > maxAppleNonceBytes {
		inputError(w, r)
		return
	}
	username, err := domain.ParseUsername(request.Username)
	if err != nil {
		inputError(w, r)
		return
	}
	p, _ := current(r)
	params := domain.UpdateIdentityParams{UserID: p.id, Username: username.String(), CurrentPassword: request.CurrentPassword, Now: a.now()}
	if request.Email != "" {
		email, err := domain.ParseEmail(request.Email)
		if err != nil {
			inputError(w, r)
			return
		}
		params.Email = email.String()
	}
	if request.Phone != "" {
		phone, err := domain.ParsePhone(request.Phone)
		if err != nil {
			inputError(w, r)
			return
		}
		params.Phone = phone.String()
	}
	for _, code := range []string{request.EmailCode, request.NewEmailCode} {
		if code == "" {
			continue
		}
		if a.emailSignIn == nil {
			writeError(w, r, http.StatusServiceUnavailable, "email_sign_in_not_enabled")
			return
		}
		if _, err := auth.ParseRegistrationVerificationCode(code); err != nil {
			inputError(w, r)
			return
		}
		params.CodePepper = a.emailSignIn.Secret
	}
	params.EmailCode, params.NewEmailCode = request.EmailCode, request.NewEmailCode
	if request.AppleIdentityToken != "" {
		if a.apple == nil {
			writeError(w, r, http.StatusServiceUnavailable, "apple_sign_in_not_enabled")
			return
		}
		identity, err := a.apple.Verify(r.Context(), request.AppleIdentityToken, request.AppleNonce)
		if err != nil {
			appleTokenError(w, r, err)
			return
		}
		params.AppleSubject = identity.Subject
	}
	// Wrong passwords count together with those at sign-in, so a stolen access
	// token cannot be used to guess the password here.
	var attempt *domain.LoginAttempt
	if request.CurrentPassword != "" {
		reserved := a.loginAttempt(r, p.id.String())
		if err := a.store.ReserveLoginAttempt(r.Context(), reserved, a.now().UTC()); err != nil {
			if errors.Is(err, domain.ErrRateLimited) {
				writeRateLimited(w, r, err)
				return
			}
			internalError(w, r, err)
			return
		}
		attempt = &reserved
	}
	user, err := a.store.UpdateIdentity(r.Context(), params)
	if attempt != nil && passwordWasRight(err) {
		a.releaseLoginAttempt(r, *attempt)
	}
	if errors.Is(err, domain.ErrUnauthorized) || errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrForbidden) {
		invalidCredentials(w, r)
		return
	}
	if err != nil {
		emailCodeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, publicUser(user))
}

// deleteAccount implements DELETE /api/v1/account: authenticated
// self-service account deletion with exact-username confirmation. The
// confirmation is parsed and canonicalized like every other username input,
// then compared by the store only against the token subject's own current
// username; no client-supplied identifier can ever select a different
// account. Admin principals are rejected outright, and the store re-checks
// the persisted role inside the deletion transaction. Success returns 204
// with no body; the caller's access and refresh tokens are dead from this
// commit onward because the account row is disabled and every refresh family
// is revoked.
func (a api) deleteAccount(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Username string `json:"username"`
	}
	if decode(w, r, &request) != nil {
		inputError(w, r)
		return
	}
	confirmation := domain.LegacyUsername
	if strings.TrimSpace(request.Username) != domain.LegacyUsername {
		username, err := domain.ParseUsername(request.Username)
		if err != nil {
			inputError(w, r)
			return
		}
		confirmation = username.String()
	}
	p, _ := current(r)
	if p.role.IsAdmin() {
		writeError(w, r, http.StatusForbidden, "forbidden")
		return
	}
	if err := a.store.DeleteAccount(r.Context(), domain.DeleteAccountParams{UserID: p.id, Username: confirmation, Now: a.now()}); err != nil {
		domainError(w, r, err)
		return
	}
	a.wakeRecordingCleaner()
	w.WriteHeader(http.StatusNoContent)
}

func (a api) entitlement(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	v, e := a.authorizer.ActiveEntitlement(r.Context(), p.id, a.now())
	if e != nil {
		domainError(w, r, e)
		return
	}
	writeJSON(w, 200, v)
}
func (a api) redeem(w http.ResponseWriter, r *http.Request) {
	var x struct {
		Code string `json:"code"`
	}
	if decode(w, r, &x) != nil {
		inputError(w, r)
		return
	}
	h, e := auth.HashRedemptionCode(x.Code)
	if e != nil {
		inputError(w, r)
		return
	}
	p, _ := current(r)
	v, e := a.store.RedeemCode(r.Context(), p.id, h, a.now())
	if e != nil {
		domainError(w, r, e)
		return
	}
	writeJSON(w, 201, v)
}
func (a api) session(w http.ResponseWriter, r *http.Request) {
	var x struct {
		InstallID      string `json:"install_id"`
		SourceLanguage string `json:"source_language"`
		TargetLanguage string `json:"target_language"`
	}
	if decode(w, r, &x) != nil {
		inputError(w, r)
		return
	}
	// The language pair only feeds the usage statistics: a pair this server
	// does not accept is dropped instead of refusing the translation session.
	source, target, err := domain.ParseSessionLanguages(x.SourceLanguage, x.TargetLanguage)
	if err != nil {
		source, target = "", ""
	}
	p, _ := current(r)
	// The pair is written with the session in one insert, not as a second
	// write after it.
	v, e := a.authorizer.CreateTranslationSessionWithLanguages(r.Context(), p.id, x.InstallID, source, target, a.now())
	if e != nil {
		domainError(w, r, e)
		return
	}
	writeJSON(w, 201, map[string]any{"session_id": v.Session.ID, "user_id": p.id, "install_id": v.Session.InstallID, "expires_at": v.Session.ExpiresAt, "extends_while_connected": a.agentServiceToken != "", "token": v.Token})
}
func (a api) sessions(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	l, o := page(r)
	v, e := a.store.ListTranslationSessions(r.Context(), p.id, l, o)
	if e != nil {
		domainError(w, r, e)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"translation_sessions": v})
}
func (a api) sessionTerminal(revoke bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, e := uuid.Parse(chi.URLParam(r, "sessionID"))
		if e != nil || id == uuid.Nil || id.String() != chi.URLParam(r, "sessionID") {
			inputError(w, r)
			return
		}
		p, _ := current(r)
		if revoke {
			e = a.authorizer.RevokeTranslationSession(r.Context(), p.id, id, a.now())
		} else {
			e = a.authorizer.EndTranslationSession(r.Context(), p.id, id, a.now())
		}
		if e != nil {
			domainError(w, r, e)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
func (a api) usage(w http.ResponseWriter, r *http.Request) {
	var x struct {
		SessionID    uuid.UUID `json:"session_id"`
		AudioSeconds int       `json:"audio_seconds"`
		Characters   int       `json:"characters"`
	}
	if decode(w, r, &x) != nil || x.SessionID == uuid.Nil || x.AudioSeconds < 0 || x.AudioSeconds > math.MaxInt32 || x.Characters < 0 || x.Characters > math.MaxInt32 {
		inputError(w, r)
		return
	}
	p, _ := current(r)
	e := a.store.CreateUsageRecord(r.Context(), domain.CreateUsageParams{UserID: p.id, SessionID: x.SessionID, AudioSeconds: x.AudioSeconds, Characters: x.Characters, Now: a.now()})
	if e != nil {
		domainError(w, r, e)
		return
	}
	w.WriteHeader(201)
}
func (a api) consent(w http.ResponseWriter, r *http.Request) {
	var x struct {
		Granted bool `json:"granted"`
	}
	if decode(w, r, &x) != nil {
		inputError(w, r)
		return
	}
	p, _ := current(r)
	v, e := a.store.CreateFeedbackConsent(r.Context(), p.id, x.Granted, a.now())
	if e != nil {
		domainError(w, r, e)
		return
	}
	writeJSON(w, 201, v)
}
func (a api) artifact(w http.ResponseWriter, r *http.Request) {
	var x struct {
		ConsentID uuid.UUID `json:"consent_id"`
		ObjectKey string    `json:"object_key"`
	}
	if decode(w, r, &x) != nil || x.ConsentID == uuid.Nil || strings.TrimSpace(x.ObjectKey) != x.ObjectKey || x.ObjectKey == "" || utf8.RuneCountInString(x.ObjectKey) > 1024 {
		inputError(w, r)
		return
	}
	p, _ := current(r)
	now := a.now()
	v, e := a.store.CreateFeedbackArtifact(r.Context(), domain.CreateArtifactParams{UserID: p.id, ConsentID: x.ConsentID, ObjectKey: x.ObjectKey, Now: now, ExpiresAt: now.Add(14 * 24 * time.Hour)})
	if e != nil {
		domainError(w, r, e)
		return
	}
	writeJSON(w, 201, v)
}
func (a api) getArtifact(w http.ResponseWriter, r *http.Request) {
	id, e := uuid.Parse(chi.URLParam(r, "artifactID"))
	if e != nil || id == uuid.Nil {
		inputError(w, r)
		return
	}
	p, _ := current(r)
	v, e := a.store.FeedbackArtifact(r.Context(), p.id, id)
	if e != nil {
		domainError(w, r, e)
		return
	}
	writeJSON(w, 200, v)
}
func page(r *http.Request) (int, int) {
	l, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	o, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if l < 1 || l > 100 {
		l = 50
	}
	if o < 0 {
		o = 0
	}
	return l, o
}

type adminUserResponse struct {
	ID         uuid.UUID  `json:"id"`
	Username   string     `json:"username,omitempty"`
	Email      string     `json:"email,omitempty"`
	Role       string     `json:"role"`
	CreatedAt  time.Time  `json:"created_at"`
	DisabledAt *time.Time `json:"disabled_at,omitempty"`
}

func adminUser(user domain.User) adminUserResponse {
	email := maskAdminEmail(user.Email)
	return adminUserResponse{ID: user.ID, Username: user.Username, Email: email, Role: user.Role, CreatedAt: user.CreatedAt, DisabledAt: user.DisabledAt}
}

func maskAdminEmail(email string) string {
	if email == "" || strings.HasPrefix(email, "phone-") && strings.HasSuffix(email, "@reserved.invalid") {
		return ""
	}
	parts := strings.SplitN(email, "@", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	local := []rune(parts[0])
	visible := string(local[:1])
	if len(local) > 2 {
		visible += string(local[len(local)-1:])
	}
	return visible + "***@" + parts[1]
}

func (a api) users(w http.ResponseWriter, r *http.Request) {
	l, o := page(r)
	search := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(search) > 254 {
		inputError(w, r)
		return
	}
	v, e := a.store.ListUsers(r.Context(), search, l, o)
	if e != nil {
		domainError(w, r, e)
		return
	}
	users := make([]adminUserResponse, len(v))
	for i, user := range v {
		users[i] = adminUser(user)
	}
	writeJSON(w, 200, map[string]any{"users": users})
}

type adminTranslationSessionResponse struct {
	ID                uuid.UUID  `json:"id"`
	InstallID         string     `json:"install_id"`
	ExpiresAt         time.Time  `json:"expires_at"`
	CreatedAt         time.Time  `json:"created_at"`
	EndedAt           *time.Time `json:"ended_at,omitempty"`
	RevokedAt         *time.Time `json:"revoked_at,omitempty"`
	TerminationReason string     `json:"termination_reason,omitempty"`
}

func maskedInstallID(value string) string {
	if len(value) <= 8 {
		return "********"
	}
	return value[:4] + "…" + value[len(value)-4:]
}

func (a api) sessionsAdmin(w http.ResponseWriter, r *http.Request) {
	user, ok := pathUUID(r, "userID")
	if !ok {
		inputError(w, r)
		return
	}
	l, o := page(r)
	v, e := a.store.ListTranslationSessions(r.Context(), user, l, o)
	if e != nil {
		domainError(w, r, e)
		return
	}
	response := make([]adminTranslationSessionResponse, len(v))
	for i, session := range v {
		response[i] = adminTranslationSessionResponse{
			ID: session.ID, InstallID: maskedInstallID(session.InstallID), ExpiresAt: session.ExpiresAt,
			CreatedAt: session.CreatedAt, EndedAt: session.EndedAt, RevokedAt: session.RevokedAt,
			TerminationReason: session.TerminationReason,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"translation_sessions": response})
}
func (a api) usageAdmin(w http.ResponseWriter, r *http.Request) {
	user, ok := pathUUID(r, "userID")
	if !ok {
		inputError(w, r)
		return
	}
	l, o := page(r)
	v, e := a.store.ListUsageRecords(r.Context(), user, l, o)
	if e != nil {
		domainError(w, r, e)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"usage_records": v})
}
