package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/config"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

type fakeAppleVerifier struct {
	identity auth.AppleIdentity
	err      error
	calls    [][2]string
}

func (f *fakeAppleVerifier) Verify(_ context.Context, token, nonce string) (auth.AppleIdentity, error) {
	f.calls = append(f.calls, [2]string{token, nonce})
	return f.identity, f.err
}

type appleHTTPStore struct {
	*captchaHTTPStore
	signIn func(domain.AppleSignInParams) (domain.AppleSignInResult, error)
	params []domain.AppleSignInParams
}

func (s *appleHTTPStore) AppleSignIn(_ context.Context, p domain.AppleSignInParams) (domain.AppleSignInResult, error) {
	s.params = append(s.params, p)
	return s.signIn(p)
}

func appleTestAPI(store businessStore, verifier appleIdentityVerifier) api {
	return api{
		store: store,
		tokens: auth.TokenIssuer{
			Issuer: "test-cloud-api", Audience: "test-clients", SessionAudience: "test-agent",
			AccessSecret: bytes.Repeat([]byte("a"), auth.MinimumSecretBytes), SessionSecret: bytes.Repeat([]byte("s"), auth.MinimumSecretBytes),
		},
		apple: verifier,
		now:   captchaTestClock,
	}
}

func postApple(t *testing.T, a api, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/apple", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	a.appleSignIn(recorder, request)
	return recorder
}

func TestAppleSignInCreatesAccountAndIssuesTokens(t *testing.T) {
	verifier := &fakeAppleVerifier{identity: auth.AppleIdentity{Subject: "001.abc", Email: "Me@PrivateRelay.AppleID.com", EmailVerified: true}}
	user := domain.User{ID: uuid.New(), Username: "apple_abc", Role: "user"}
	store := &appleHTTPStore{captchaHTTPStore: &captchaHTTPStore{}, signIn: func(domain.AppleSignInParams) (domain.AppleSignInResult, error) {
		return domain.AppleSignInResult{User: user, Created: true}, nil
	}}
	response := postApple(t, appleTestAPI(store, verifier), `{"identity_token":"jwt","nonce":"raw"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d %s", response.Code, response.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["access_token"] == "" || body["refresh_token"] == "" || body["created"] != true || body["token_type"] != "Bearer" {
		t.Fatalf("body = %v", body)
	}
	if verifier.calls[0] != [2]string{"jwt", "raw"} {
		t.Fatalf("verifier called with %v", verifier.calls)
	}
	p := store.params[0]
	if p.Subject != "001.abc" || p.Email != "me@privaterelay.appleid.com" || !strings.HasPrefix(p.Username, "apple_") || len(p.Username) != len("apple_")+12 {
		t.Fatalf("params = %+v", p)
	}
	if _, err := domain.ParseUsername(p.Username); err != nil {
		t.Fatalf("generated username invalid: %v", err)
	}
	if ok, _ := auth.VerifyPassword(p.PasswordHash, ""); ok || !strings.HasPrefix(p.PasswordHash, "$argon2id$") {
		t.Fatalf("password hash = %q", p.PasswordHash)
	}
	if !p.Now.Equal(captchaTestClock()) {
		t.Fatalf("now = %v", p.Now)
	}
}

func TestAppleSignInDropsUnverifiedEmail(t *testing.T) {
	verifier := &fakeAppleVerifier{identity: auth.AppleIdentity{Subject: "001.abc", Email: "me@example.com", EmailVerified: false}}
	store := &appleHTTPStore{captchaHTTPStore: &captchaHTTPStore{}, signIn: func(domain.AppleSignInParams) (domain.AppleSignInResult, error) {
		return domain.AppleSignInResult{User: domain.User{ID: uuid.New(), Role: "user"}}, nil
	}}
	response := postApple(t, appleTestAPI(store, verifier), `{"identity_token":"jwt","nonce":"raw"}`)
	if response.Code != http.StatusOK || store.params[0].Email != "" {
		t.Fatalf("status = %d email = %q", response.Code, store.params[0].Email)
	}
	if strings.Contains(response.Body.String(), `"created":true`) {
		t.Fatalf("existing account reported as created: %s", response.Body.String())
	}
}

func TestAppleSignInErrors(t *testing.T) {
	okVerifier := &fakeAppleVerifier{identity: auth.AppleIdentity{Subject: "s"}}
	storeReturning := func(err error) *appleHTTPStore {
		return &appleHTTPStore{captchaHTTPStore: &captchaHTTPStore{}, signIn: func(domain.AppleSignInParams) (domain.AppleSignInResult, error) {
			return domain.AppleSignInResult{}, err
		}}
	}
	cases := []struct {
		name     string
		api      api
		body     string
		status   int
		errorKey string
	}{
		{"not configured", appleTestAPI(storeReturning(nil), nil), `{"identity_token":"j","nonce":"n"}`, 503, "apple_sign_in_not_enabled"},
		{"missing nonce", appleTestAPI(storeReturning(nil), okVerifier), `{"identity_token":"j"}`, 400, ""},
		{"missing token", appleTestAPI(storeReturning(nil), okVerifier), `{"nonce":"n"}`, 400, ""},
		{"oversized token", appleTestAPI(storeReturning(nil), okVerifier), `{"identity_token":"` + strings.Repeat("x", maxAppleIdentityTokenBytes+1) + `","nonce":"n"}`, 400, ""},
		{"bad token", appleTestAPI(storeReturning(nil), &fakeAppleVerifier{err: auth.ErrAppleTokenInvalid}), `{"identity_token":"j","nonce":"n"}`, 401, "invalid_apple_token"},
		{"apple down", appleTestAPI(storeReturning(nil), &fakeAppleVerifier{err: auth.ErrAppleUnavailable}), `{"identity_token":"j","nonce":"n"}`, 503, "apple_unavailable"},
		{"email in use", appleTestAPI(storeReturning(domain.ErrConflict), okVerifier), `{"identity_token":"j","nonce":"n"}`, 409, "email_in_use"},
		{"disabled account", appleTestAPI(storeReturning(domain.ErrForbidden), okVerifier), `{"identity_token":"j","nonce":"n"}`, 403, "account_disabled"},
		{"store failure", appleTestAPI(storeReturning(errors.New("db down")), okVerifier), `{"identity_token":"j","nonce":"n"}`, 500, "internal_error"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			response := postApple(t, c.api, c.body)
			if response.Code != c.status || (c.errorKey != "" && !strings.Contains(response.Body.String(), c.errorKey)) {
				t.Fatalf("got %d %s, want %d %s", response.Code, response.Body.String(), c.status, c.errorKey)
			}
		})
	}
}

func TestAppleRouteFailsClosedWhenNotConfigured(t *testing.T) {
	router := NewRouter(RouterOptions{
		Config: config.Config{Environment: "test", DatabaseTimeout: time.Second, RateLimitRPS: 1000, RateLimitBurst: 1000},
		Store:  &captchaHTTPStore{},
		Tokens: auth.TokenIssuer{
			Issuer: "test-cloud-api", Audience: "test-clients", SessionAudience: "test-agent",
			AccessSecret: bytes.Repeat([]byte("a"), auth.MinimumSecretBytes), SessionSecret: bytes.Repeat([]byte("s"), auth.MinimumSecretBytes),
		},
		Now: captchaTestClock,
	})
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/apple", strings.NewReader(`{"identity_token":"j","nonce":"n"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "apple_sign_in_not_enabled") {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
}

func TestAppleReservedEmailIsHiddenAndStable(t *testing.T) {
	email := domain.AppleReservedEmail("001.abc")
	if email != domain.AppleReservedEmail("001.abc") || email == domain.AppleReservedEmail("001.abd") {
		t.Fatalf("reserved email not stable/unique: %s", email)
	}
	if _, err := domain.ParseEmail(email); err != nil {
		t.Fatalf("reserved email does not satisfy the users email constraint: %v", err)
	}
	if !domain.IsReservedEmail(email) || !domain.IsReservedEmail("phone-x@reserved.invalid") || domain.IsReservedEmail("apple-x@example.com") {
		t.Fatal("IsReservedEmail misclassified")
	}
}
