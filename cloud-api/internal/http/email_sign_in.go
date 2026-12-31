package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/domain"
)

type emailSignInStore interface {
	CreateEmailSignInCode(context.Context, domain.CreateEmailSignInCodeParams) error
	DropEmailSignInCode(ctx context.Context, email string, codeHash []byte) error
	EmailSignIn(context.Context, domain.EmailSignInParams) (domain.EmailSignInResult, error)
}

func (a api) emailSignInStore(w http.ResponseWriter, r *http.Request) (emailSignInStore, bool) {
	store, ok := a.store.(emailSignInStore)
	if a.emailSignIn == nil || !ok {
		writeError(w, r, http.StatusServiceUnavailable, "email_sign_in_not_enabled")
		return nil, false
	}
	return store, true
}

// emailCodeRequest handles POST /api/v1/auth/email-codes: {"email": "..."}.
//
// The answer is the same for addresses with and without an account, so it
// never tells a stranger who is registered.
func (a api) emailCodeRequest(w http.ResponseWriter, r *http.Request) {
	store, ok := a.emailSignInStore(w, r)
	if !ok {
		return
	}
	var x struct {
		Email string `json:"email"`
	}
	if decode(w, r, &x) != nil {
		inputError(w, r)
		return
	}
	email, err := domain.ParseEmail(x.Email)
	if err != nil {
		inputError(w, r)
		return
	}
	code, params, err := a.emailSignIn.Issue(email, trustedClientIP(r), a.now())
	if err != nil {
		domainError(w, r, err)
		return
	}
	if err := store.CreateEmailSignInCode(r.Context(), params); err != nil {
		if errors.Is(err, domain.ErrRateLimited) {
			writeRateLimited(w, r, err)
			return
		}
		domainError(w, r, err)
		return
	}
	if err := a.emailSignIn.Sender.SendSignInCode(r.Context(), params.Email, code); err != nil {
		// The caller may be gone by now; the undelivered code still has to go,
		// or the address would have to wait out the resend delay.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
		defer cancel()
		dropped := store.DropEmailSignInCode(ctx, params.Email, params.CodeHash) == nil
		if a.logger != nil {
			// Never the address, the code or the mail server's answer, which
			// can quote both.
			a.logger.Warn("email sign-in code was not delivered", "request_id", RequestIDFromContext(r.Context()), "code_dropped", dropped)
		}
		writeError(w, r, http.StatusServiceUnavailable, "email_delivery_failed")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int{
		"expires_in":   int(domain.EmailSignInCodeTTL.Seconds()),
		"resend_after": int(domain.EmailSignInResendDelay.Seconds()),
	})
}

// emailCodeConfirm handles POST /api/v1/auth/email-codes/confirm:
// {"email": "...", "code": "123456", "password": "..."}, password optional.
// On success it answers like /auth/apple: a token pair plus "created".
func (a api) emailCodeConfirm(w http.ResponseWriter, r *http.Request) {
	store, ok := a.emailSignInStore(w, r)
	if !ok {
		return
	}
	var x struct {
		Email    string `json:"email"`
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if decode(w, r, &x) != nil || len(x.Password) > domain.MaxPasswordBytes {
		inputError(w, r)
		return
	}
	email, err := domain.ParseEmail(x.Email)
	if err != nil {
		inputError(w, r)
		return
	}
	code, err := auth.ParseRegistrationVerificationCode(x.Code)
	if err != nil {
		inputError(w, r)
		return
	}
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		internalError(w, r, err)
		return
	}
	result, err := store.EmailSignIn(r.Context(), domain.EmailSignInParams{
		Email: email.String(), Code: code, CodePepper: a.emailSignIn.Secret, Password: x.Password,
		Username: "user_" + hex.EncodeToString(suffix), Now: a.now(),
	})
	switch {
	case err == nil:
		a.issueTokensWith(w, r, result.User, map[string]any{"created": result.Created})
	case errors.Is(err, domain.ErrUnauthorized):
		invalidCredentials(w, r)
	default:
		emailCodeError(w, r, err)
	}
}

// emailCodeError names the outcomes of a code. None of them is a 401: clients
// answer that by refreshing their tokens and sending the request again, which
// would use up a second attempt.
func emailCodeError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, domain.ErrEmailCodeInvalid):
		writeError(w, r, http.StatusBadRequest, "invalid_email_code")
	case errors.Is(err, domain.ErrPasswordRequired):
		writeError(w, r, http.StatusConflict, "password_required")
	case errors.Is(err, domain.ErrEmailNotVerified):
		writeError(w, r, http.StatusConflict, "email_not_verified")
	default:
		domainError(w, r, err)
	}
}
