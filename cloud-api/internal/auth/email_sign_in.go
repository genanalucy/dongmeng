package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"net/netip"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
)

// SignInCodeSender delivers one sign-in code.
type SignInCodeSender interface {
	SendSignInCode(ctx context.Context, email, code string) error
}

// EmailSignInService makes the codes for POST /api/v1/auth/email-codes. The
// store keeps only a salted hash keyed with Secret.
type EmailSignInService struct {
	Secret []byte
	Sender SignInCodeSender
	// GenerateCode defaults to six random digits; tests replace it.
	GenerateCode func() (string, error)
}

func NewEmailSignInService(service EmailSignInService) (*EmailSignInService, error) {
	if len(service.Secret) < MinimumSecretBytes || service.Sender == nil {
		return nil, fmt.Errorf("%w: email sign-in needs a secret and a sender", domain.ErrInvalid)
	}
	if service.GenerateCode == nil {
		service.GenerateCode = generateSixDigitCode
	}
	return &service, nil
}

// Issue returns a new code and the row to store for it.
func (s EmailSignInService) Issue(email domain.Email, clientIP netip.Addr, now time.Time) (string, domain.CreateEmailSignInCodeParams, error) {
	if !clientIP.IsValid() {
		return "", domain.CreateEmailSignInCodeParams{}, fmt.Errorf("%w: client IP is required", domain.ErrInvalid)
	}
	code, err := s.GenerateCode()
	if err != nil {
		return "", domain.CreateEmailSignInCodeParams{}, err
	}
	salt, err := generateRegistrationVerificationSalt()
	if err != nil {
		return "", domain.CreateEmailSignInCodeParams{}, err
	}
	hash, err := hashCode(s.Secret, salt, code)
	if err != nil {
		return "", domain.CreateEmailSignInCodeParams{}, err
	}
	now = now.UTC()
	return code, domain.CreateEmailSignInCodeParams{
		Email: email.String(), CodeHash: hash, CodeSalt: salt, ExpiresAt: now.Add(domain.EmailSignInCodeTTL),
		EmailRateLimitKey: s.limitKey("email:" + email.String()), IPRateLimitKey: s.limitKey("ip:" + domain.ClientNetwork(clientIP)), Now: now,
	}, nil
}

func (s EmailSignInService) limitKey(value string) []byte {
	mac := hmac.New(sha256.New, s.Secret)
	_, _ = mac.Write([]byte("email-sign-in:" + value))
	return mac.Sum(nil)
}
