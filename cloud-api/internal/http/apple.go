package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/domain"
)

const (
	maxAppleIdentityTokenBytes = 8 << 10
	maxAppleNonceBytes         = 256
)

// appleIdentityVerifier is satisfied by auth.AppleVerifier.
type appleIdentityVerifier interface {
	Verify(ctx context.Context, identityToken, rawNonce string) (auth.AppleIdentity, error)
}

type appleSignInStore interface {
	AppleSignIn(context.Context, domain.AppleSignInParams) (domain.AppleSignInResult, error)
}

// appleSignIn handles POST /api/v1/auth/apple.
//
// Body: {"identity_token": "<JWT from Sign in with Apple>", "nonce": "<raw nonce>"}.
// On success it returns the same token pair as /auth/login plus "created",
// which is true when this call created the account (and its trial).
func (a api) appleSignIn(w http.ResponseWriter, r *http.Request) {
	store, ok := a.store.(appleSignInStore)
	if a.apple == nil || !ok {
		writeError(w, r, http.StatusServiceUnavailable, "apple_sign_in_not_enabled")
		return
	}
	var x struct {
		IdentityToken string `json:"identity_token"`
		Nonce         string `json:"nonce"`
	}
	if decode(w, r, &x) != nil || x.IdentityToken == "" || x.Nonce == "" ||
		len(x.IdentityToken) > maxAppleIdentityTokenBytes || len(x.Nonce) > maxAppleNonceBytes {
		inputError(w, r)
		return
	}
	identity, err := a.apple.Verify(r.Context(), x.IdentityToken, x.Nonce)
	if err != nil {
		appleTokenError(w, r, err)
		return
	}
	email := ""
	if identity.EmailVerified && identity.Email != "" {
		if parsed, err := domain.ParseEmail(identity.Email); err == nil {
			email = parsed.String()
		}
	}
	username, passwordHash, err := newAppleAccountSecrets()
	if err != nil {
		internalError(w, r, err)
		return
	}
	result, err := store.AppleSignIn(r.Context(), domain.AppleSignInParams{
		Subject:      identity.Subject,
		Email:        email,
		Username:     username,
		PasswordHash: passwordHash,
		Now:          a.now(),
	})
	switch {
	case err == nil:
	case errors.Is(err, domain.ErrConflict):
		// The Apple email already belongs to a password account; never merge
		// silently. The client offers "sign in with your existing account".
		writeError(w, r, http.StatusConflict, "email_in_use")
		return
	case errors.Is(err, domain.ErrForbidden):
		writeError(w, r, http.StatusForbidden, "account_disabled")
		return
	default:
		domainError(w, r, err)
		return
	}
	a.issueTokensWith(w, r, result.User, map[string]any{"created": result.Created})
}

// appleTokenError answers 503 when Apple could not be asked: the user did
// nothing wrong, trying again later helps, and the health check counts it.
func appleTokenError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, auth.ErrAppleUnavailable) {
		slog.ErrorContext(r.Context(), "apple keys unavailable", append([]any{"request_id", RequestIDFromContext(r.Context())}, failureKind(err)...)...)
		writeError(w, r, http.StatusServiceUnavailable, "apple_unavailable")
		return
	}
	writeError(w, r, http.StatusUnauthorized, "invalid_apple_token")
}

// newAppleAccountSecrets returns a random username and an unusable password
// hash for a new Apple-only account. Nobody ever learns the password, so the
// account can only be entered through Sign in with Apple.
func newAppleAccountSecrets() (string, string, error) {
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		return "", "", err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", "", err
	}
	hash, err := auth.HashPassword(base64.RawURLEncoding.EncodeToString(secret))
	if err != nil {
		return "", "", err
	}
	return "apple_" + hex.EncodeToString(suffix), hash, nil
}
