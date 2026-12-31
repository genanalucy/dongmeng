package httpapi

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

func loginFrom(router http.Handler, peer, forwarded, identifier, password string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"identifier":"`+identifier+`","password":"`+password+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = peer
	if forwarded != "" {
		req.Header.Set("X-Forwarded-For", forwarded)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	return response
}

func TestLoginCountsOneAccountOnceWhateverTheIdentifier(t *testing.T) {
	hash, err := auth.HashPassword("Aa123456")
	if err != nil {
		t.Fatal(err)
	}
	store := &adminContractStore{enabled: true, phoneUser: domain.User{ID: uuid.New(), Username: "alice_01", Role: string(domain.RoleUser)}, phoneHash: hash}
	router, _, _ := newAdminContractRouter(t, store)
	for _, identifier := range []string{"alice_01", "alice@example.com", "13800138000"} {
		if response := loginFrom(router, "203.0.113.7:1", "", identifier, "Wrong123"); response.Code != http.StatusUnauthorized {
			t.Fatalf("%s: %d %s", identifier, response.Code, response.Body)
		}
	}
	first := store.loginAttempts[0]
	for _, attempt := range store.loginAttempts[1:] {
		if !bytes.Equal(attempt.Account, first.Account) || !bytes.Equal(attempt.AccountAndIP, first.AccountAndIP) || !bytes.Equal(attempt.IP, first.IP) {
			t.Fatal("another identifier of the same account got its own count")
		}
	}
	if store.loginReleases != 0 {
		t.Fatal("a wrong password was taken back")
	}
	if response := loginFrom(router, "203.0.113.7:1", "", "alice_01", "Aa123456"); response.Code != http.StatusOK || store.loginReleases != 1 {
		t.Fatalf("right password: %d, releases %d", response.Code, store.loginReleases)
	}
}

func TestLoginLimitAnswersTheSameForKnownAndUnknownAccounts(t *testing.T) {
	store := &adminContractStore{enabled: true, loginLimitErr: domain.RateLimitedError{RetryAfterSeconds: 1200}}
	router, _, _ := newAdminContractRouter(t, store)
	for _, known := range []bool{true, false} {
		if known {
			store.phoneUser = domain.User{ID: uuid.New(), Role: string(domain.RoleUser)}
		} else {
			store.phoneUser = domain.User{}
		}
		response := loginFrom(router, "203.0.113.7:1", "", "alice_01", "Aa123456")
		if response.Code != http.StatusTooManyRequests || response.Header().Get("Retry-After") != "1200" || !strings.Contains(response.Body.String(), "rate_limited") {
			t.Fatalf("known=%v: %d %s", known, response.Code, response.Body)
		}
	}
	if len(store.refreshes) != 0 {
		t.Fatal("tokens were issued past the limit")
	}
}

func TestLoginLimitNetworkOfTheClient(t *testing.T) {
	store := &adminContractStore{enabled: true}
	router, _, _ := newAdminContractRouter(t, store)
	attempt := func(peer, forwarded string) domain.LoginAttempt {
		loginFrom(router, peer, forwarded, "nobody_01", "Wrong123")
		return store.loginAttempts[len(store.loginAttempts)-1]
	}
	direct := attempt("203.0.113.7:1", "")
	if behindProxy := attempt("127.0.0.1:1", "203.0.113.7"); !bytes.Equal(direct.IP, behindProxy.IP) {
		t.Fatal("the proxy's client was not used")
	}
	if spoofed := attempt("203.0.113.7:1", "198.51.100.9"); !bytes.Equal(direct.IP, spoofed.IP) {
		t.Fatal("a client could choose its own address")
	}
	if unnamed := attempt("127.0.0.1:1", ""); unnamed.IP != nil || len(unnamed.AccountAndIP) == 0 {
		t.Fatal("clients the proxy did not name must not share one network count")
	}
	if a, b := attempt("[2001:db8:1:2::1]:1", ""), attempt("[2001:db8:1:2:ffff::9]:1", ""); !bytes.Equal(a.IP, b.IP) {
		t.Fatal("one IPv6 network got several counts")
	}
}
