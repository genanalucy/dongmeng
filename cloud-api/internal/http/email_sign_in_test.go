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

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

type emailHTTPStore struct {
	*captchaHTTPStore
	created   []domain.CreateEmailSignInCodeParams
	createErr error
	dropped   [][]byte
	signIns   []domain.EmailSignInParams
	result    domain.EmailSignInResult
	signInErr error
}

func (s *emailHTTPStore) CreateEmailSignInCode(_ context.Context, x domain.CreateEmailSignInCodeParams) error {
	s.created = append(s.created, x)
	return s.createErr
}

func (s *emailHTTPStore) DropEmailSignInCode(_ context.Context, _ string, hash []byte) error {
	s.dropped = append(s.dropped, hash)
	return nil
}

func (s *emailHTTPStore) EmailSignIn(_ context.Context, x domain.EmailSignInParams) (domain.EmailSignInResult, error) {
	s.signIns = append(s.signIns, x)
	return s.result, s.signInErr
}

type fakeSignInSender struct {
	sent [][2]string
	err  error
}

func (s *fakeSignInSender) SendSignInCode(_ context.Context, email, code string) error {
	s.sent = append(s.sent, [2]string{email, code})
	return s.err
}

func emailSignInForTest(t *testing.T, sender auth.SignInCodeSender) *auth.EmailSignInService {
	t.Helper()
	service, err := auth.NewEmailSignInService(auth.EmailSignInService{Secret: bytes.Repeat([]byte("e"), auth.MinimumSecretBytes), Sender: sender, GenerateCode: func() (string, error) { return "012345", nil }})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func emailRouter(t *testing.T, store businessStore, service *auth.EmailSignInService) http.Handler {
	t.Helper()
	return NewRouter(RouterOptions{Config: configForTest(), Store: store, EmailSignIn: service, Now: captchaTestClock, Tokens: auth.TokenIssuer{
		Issuer: "test-cloud-api", Audience: "test-clients", SessionAudience: "test-agent",
		AccessSecret: bytes.Repeat([]byte("a"), auth.MinimumSecretBytes), SessionSecret: bytes.Repeat([]byte("s"), auth.MinimumSecretBytes),
	}})
}

func postEmail(router http.Handler, path, body string) *httptest.ResponseRecorder {
	return accountRequest(router, http.MethodPost, path, "", body)
}

func TestEmailCodeRequestSendsTheCodeAndKeepsItOutOfTheAnswer(t *testing.T) {
	store, sender := &emailHTTPStore{captchaHTTPStore: &captchaHTTPStore{}}, &fakeSignInSender{}
	response := postEmail(emailRouter(t, store, emailSignInForTest(t, sender)), "/api/v1/auth/email-codes", `{"email":" Me@Example.Test "}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d %s", response.Code, response.Body.String())
	}
	var body map[string]int
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || len(body) != 2 || body["expires_in"] != 600 || body["resend_after"] != 60 {
		t.Fatalf("body = %s", response.Body.String())
	}
	if len(sender.sent) != 1 || sender.sent[0] != [2]string{"me@example.test", "012345"} {
		t.Fatalf("sent = %v", sender.sent)
	}
	if len(store.created) != 1 || store.created[0].Email != "me@example.test" || len(store.created[0].CodeHash) != 32 || len(store.dropped) != 0 {
		t.Fatalf("stored = %+v", store.created)
	}
}

func TestEmailCodeRequestFailures(t *testing.T) {
	for _, test := range []struct {
		name, body, code string
		createErr, send  error
		status           int
		dropped          int
	}{
		{name: "bad address", body: `{"email":"nope"}`, code: "invalid_request", status: http.StatusBadRequest},
		{name: "asked too often", body: `{"email":"me@example.test"}`, code: "rate_limited", createErr: domain.RateLimitedError{RetryAfterSeconds: 42}, status: http.StatusTooManyRequests},
		{name: "database down", body: `{"email":"me@example.test"}`, code: "internal_error", createErr: errors.New("down"), status: http.StatusInternalServerError},
		{name: "mail not accepted", body: `{"email":"me@example.test"}`, code: "email_delivery_failed", send: errors.New("me@example.test refused"), status: http.StatusServiceUnavailable, dropped: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, sender := &emailHTTPStore{captchaHTTPStore: &captchaHTTPStore{}, createErr: test.createErr}, &fakeSignInSender{err: test.send}
			response := postEmail(emailRouter(t, store, emailSignInForTest(t, sender)), "/api/v1/auth/email-codes", test.body)
			if response.Code != test.status || !strings.Contains(response.Body.String(), test.code) || strings.Contains(response.Body.String(), "example.test") {
				t.Fatalf("response = %d %s", response.Code, response.Body.String())
			}
			if len(store.dropped) != test.dropped || (test.send == nil && len(sender.sent) != 0) {
				t.Fatalf("dropped %d, sent %v", len(store.dropped), sender.sent)
			}
			if test.status == http.StatusTooManyRequests && response.Header().Get("Retry-After") != "42" {
				t.Fatalf("Retry-After = %q", response.Header().Get("Retry-After"))
			}
		})
	}
}

func TestEmailCodeConfirmIssuesTokens(t *testing.T) {
	store := &emailHTTPStore{captchaHTTPStore: &captchaHTTPStore{}, result: domain.EmailSignInResult{User: domain.User{ID: uuid.New(), Role: "user"}, Created: true}}
	service := emailSignInForTest(t, &fakeSignInSender{})
	response := postEmail(emailRouter(t, store, service), "/api/v1/auth/email-codes/confirm", `{"email":"Me@Example.Test","code":"012345"}`)
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != http.StatusOK || body["access_token"] == "" || body["refresh_token"] == "" || body["created"] != true {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
	x := store.signIns[0]
	if x.Email != "me@example.test" || x.Code != "012345" || x.Password != "" || !bytes.Equal(x.CodePepper, service.Secret) || !x.Now.Equal(captchaTestClock()) {
		t.Fatalf("params = %+v", x)
	}
	if _, err := domain.ParseUsername(x.Username); err != nil || !strings.HasPrefix(x.Username, "user_") {
		t.Fatalf("username = %q", x.Username)
	}
}

func TestEmailCodeConfirmFailures(t *testing.T) {
	const good = `{"email":"me@example.test","code":"012345"}`
	for _, test := range []struct {
		name, body, code string
		err              error
		status           int
	}{
		{"short code", `{"email":"me@example.test","code":"123"}`, "invalid_request", nil, http.StatusBadRequest},
		{"wrong code", good, "invalid_email_code", domain.ErrEmailCodeInvalid, http.StatusBadRequest},
		{"unverified address", good, "password_required", domain.ErrPasswordRequired, http.StatusConflict},
		{"wrong password", `{"email":"me@example.test","code":"012345","password":"x"}`, "invalid_credentials", domain.ErrUnauthorized, http.StatusUnauthorized},
		{"disabled", good, "account_disabled", domain.ErrAccountDisabled, http.StatusForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := &emailHTTPStore{captchaHTTPStore: &captchaHTTPStore{}, signInErr: test.err}
			response := postEmail(emailRouter(t, store, emailSignInForTest(t, &fakeSignInSender{})), "/api/v1/auth/email-codes/confirm", test.body)
			if response.Code != test.status || !strings.Contains(response.Body.String(), test.code) || len(store.refreshes) != 0 {
				t.Fatalf("response = %d %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestEmailCodeRoutesFailClosedWhenNotConfigured(t *testing.T) {
	store := &emailHTTPStore{captchaHTTPStore: &captchaHTTPStore{}}
	router := emailRouter(t, store, nil)
	for _, path := range []string{"/api/v1/auth/email-codes", "/api/v1/auth/email-codes/confirm"} {
		response := postEmail(router, path, `{"email":"me@example.test","code":"012345"}`)
		if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "email_sign_in_not_enabled") || len(store.created)+len(store.signIns) != 0 {
			t.Fatalf("%s = %d %s", path, response.Code, response.Body.String())
		}
	}
}

func TestAccountIdentityConfirmations(t *testing.T) {
	owner := uuid.New()
	verifier := &fakeAppleVerifier{identity: auth.AppleIdentity{Subject: "001.abc"}}
	for _, test := range []struct {
		name, body string
		apple      appleIdentityVerifier
		email      bool
		storeErr   error
		status     int
		code       string
		check      func(domain.UpdateIdentityParams) bool
	}{
		{name: "apple keeps email and phone", body: `{"username":"new_name","apple_identity_token":"jwt","apple_nonce":"raw"}`, apple: verifier, status: 200, check: func(p domain.UpdateIdentityParams) bool {
			return p.AppleSubject == "001.abc" && p.Email == "" && p.Phone == "" && p.CurrentPassword == "" && p.EmailCode == ""
		}},
		{name: "code with a new address", body: `{"username":"new_name","email":"new@example.test","email_code":"111111","new_email_code":"222222"}`, email: true, status: 200, check: func(p domain.UpdateIdentityParams) bool {
			return p.EmailCode == "111111" && p.NewEmailCode == "222222" && p.Email == "new@example.test" && len(p.CodePepper) != 0 && !p.Now.IsZero()
		}},
		{name: "no confirmation", body: `{"username":"new_name"}`, status: 400, code: "invalid_request"},
		{name: "new code alone", body: `{"username":"new_name","email":"new@example.test","new_email_code":"222222"}`, email: true, status: 400, code: "invalid_request"},
		{name: "two confirmations", body: `{"username":"new_name","current_password":"x","email_code":"111111"}`, email: true, status: 400, code: "invalid_request"},
		{name: "apple without nonce", body: `{"username":"new_name","apple_identity_token":"jwt"}`, apple: verifier, status: 400, code: "invalid_request"},
		{name: "apple off", body: `{"username":"new_name","apple_identity_token":"jwt","apple_nonce":"raw"}`, status: 503, code: "apple_sign_in_not_enabled"},
		{name: "apple refused", body: `{"username":"new_name","apple_identity_token":"jwt","apple_nonce":"raw"}`, apple: &fakeAppleVerifier{err: auth.ErrAppleTokenInvalid}, status: 401, code: "invalid_apple_token"},
		{name: "apple down", body: `{"username":"new_name","apple_identity_token":"jwt","apple_nonce":"raw"}`, apple: &fakeAppleVerifier{err: auth.ErrAppleUnavailable}, status: 503, code: "apple_unavailable"},
		{name: "codes off", body: `{"username":"new_name","email_code":"111111"}`, status: 503, code: "email_sign_in_not_enabled"},
		{name: "wrong code", body: `{"username":"new_name","email_code":"111111"}`, email: true, storeErr: domain.ErrEmailCodeInvalid, status: 400, code: "invalid_email_code"},
		{name: "unproven address", body: `{"username":"new_name","email":"new@example.test","apple_identity_token":"jwt","apple_nonce":"raw"}`, apple: verifier, storeErr: domain.ErrEmailNotVerified, status: 409, code: "email_not_verified"},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := &accountTestStore{adminContractStore: adminContractStore{enabled: true}, identity: domain.User{ID: owner, Username: "new_name", Role: "user"}, identityErr: test.storeErr}
			a := api{store: store, apple: test.apple, now: captchaTestClock}
			if test.email {
				a.emailSignIn = emailSignInForTest(t, &fakeSignInSender{})
			}
			request := httptest.NewRequest(http.MethodPatch, "/api/v1/account/identity", strings.NewReader(test.body))
			request.Header.Set("Content-Type", "application/json")
			request = request.WithContext(context.WithValue(request.Context(), principalKey{}, principal{id: owner, role: domain.RoleUser}))
			response := httptest.NewRecorder()
			a.accountIdentity(response, request)
			if response.Code != test.status || !strings.Contains(response.Body.String(), test.code) {
				t.Fatalf("response = %d %s", response.Code, response.Body.String())
			}
			if reached := store.identityInput.UserID == owner; reached != (test.status == 200 || test.storeErr != nil) {
				t.Fatalf("store reached = %v", reached)
			}
			if test.check != nil && !test.check(store.identityInput) {
				t.Fatalf("params = %+v", store.identityInput)
			}
		})
	}
}
