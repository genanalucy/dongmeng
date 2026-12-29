package auth

import (
	"bytes"
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
)

type discardSignInSender struct{}

func (discardSignInSender) SendSignInCode(context.Context, string, string) error { return nil }

func TestNewEmailSignInServiceFailsClosed(t *testing.T) {
	secret := bytes.Repeat([]byte("e"), MinimumSecretBytes)
	for name, service := range map[string]EmailSignInService{
		"no secret":    {Sender: discardSignInSender{}},
		"short secret": {Secret: secret[:MinimumSecretBytes-1], Sender: discardSignInSender{}},
		"no sender":    {Secret: secret},
	} {
		if _, err := NewEmailSignInService(service); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

func TestEmailSignInIssueStoresOnlyAKeyedHash(t *testing.T) {
	service, err := NewEmailSignInService(EmailSignInService{Secret: bytes.Repeat([]byte("e"), MinimumSecretBytes), Sender: discardSignInSender{}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 27, 1, 0, 0, 0, time.UTC)
	ip := netip.MustParseAddr("203.0.113.7")
	code, first, err := service.Issue("me@example.test", ip, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseRegistrationVerificationCode(code); err != nil {
		t.Fatalf("code = %q", code)
	}
	if !constantTimeCodeMatch(service.Secret, first.CodeSalt, first.CodeHash, code) || bytes.Contains(first.CodeHash, []byte(code)) {
		t.Fatal("stored hash does not belong to the code")
	}
	if !first.ExpiresAt.Equal(now.Add(domain.EmailSignInCodeTTL)) || !first.Now.Equal(now) {
		t.Fatalf("times = %+v", first)
	}
	_, second, err := service.Issue("other@example.test", ip, now)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first.CodeSalt, second.CodeSalt) || bytes.Equal(first.EmailRateLimitKey, second.EmailRateLimitKey) || !bytes.Equal(first.IPRateLimitKey, second.IPRateLimitKey) || bytes.Equal(first.EmailRateLimitKey, first.IPRateLimitKey) {
		t.Fatal("salts or rate limit keys are not separated")
	}
	_, home, err := service.Issue("me@example.test", netip.MustParseAddr("2001:db8:1:1::1"), now)
	if err != nil {
		t.Fatal(err)
	}
	_, sameHome, err := service.Issue("me@example.test", netip.MustParseAddr("2001:db8:1:1::2"), now)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(home.IPRateLimitKey, sameHome.IPRateLimitKey) {
		t.Fatal("two addresses of one IPv6 network count separately")
	}
	if _, _, err := service.Issue("me@example.test", netip.Addr{}, now); err == nil {
		t.Fatal("a request without a client address was accepted")
	}
}

func TestEmailCodeAccountHasNoUsablePassword(t *testing.T) {
	for _, password := range []string{"", domain.EmailCodeAccountPasswordHash} {
		if ok, _ := VerifyPassword(domain.EmailCodeAccountPasswordHash, password); ok {
			t.Fatalf("password %q opened an email-code account", password)
		}
	}
	if n := len(domain.EmailCodeAccountPasswordHash); n < 20 || n > 1024 {
		t.Fatalf("sentinel length %d violates users_password_hash_nonempty", n)
	}
}
