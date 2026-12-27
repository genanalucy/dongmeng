package domain

import (
	"errors"
	"time"
)

var (
	// ErrEmailCodeInvalid covers a wrong, expired, used-up or never requested
	// code alike, so callers cannot tell them apart.
	ErrEmailCodeInvalid = errors.New("email code invalid")
	// ErrPasswordRequired means the code was right but the account's address
	// was never verified: its password is needed once.
	ErrPasswordRequired = errors.New("password required")
	// ErrEmailNotVerified means an account confirmed without a password asked
	// for a new address without proving it.
	ErrEmailNotVerified = errors.New("email not verified")
)

const (
	EmailSignInCodeTTL     = 10 * time.Minute
	EmailSignInResendDelay = time.Minute
	EmailSignInMaxAttempts = 5
	EmailSignInPerHour     = 5
	EmailSignInIPPerHour   = 20
)

// EmailCodeAccountPasswordHash is stored for accounts created by an email
// code. It satisfies the column's length constraint, and the password
// verifier can never accept it.
const EmailCodeAccountPasswordHash = "email-code-account-has-no-password-sentinel"

type CreateEmailSignInCodeParams struct {
	Email             string
	CodeHash          []byte
	CodeSalt          []byte
	ExpiresAt         time.Time
	EmailRateLimitKey []byte
	IPRateLimitKey    []byte
	Now               time.Time
}

// EmailSignInParams confirms one code. Username is only used when the address
// is new. Password is only checked when an existing account's address was
// never verified.
type EmailSignInParams struct {
	Email      string
	Code       string
	CodePepper []byte
	Password   string
	Username   string
	Now        time.Time
}

type EmailSignInResult struct {
	User    User
	Created bool
}
