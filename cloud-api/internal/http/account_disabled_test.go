package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

type authStateStore struct {
	accountTestStore
	state domain.UserAuthState
}

func (s *authStateStore) UserAuthState(context.Context, uuid.UUID) (domain.UserAuthState, error) {
	return s.state, nil
}

func (s *authStateStore) RotateRefreshToken(context.Context, []byte, []byte, time.Time, time.Time) (domain.RefreshToken, domain.RefreshToken, error) {
	return domain.RefreshToken{}, domain.RefreshToken{}, domain.ErrAccountDisabled
}

func TestDisabledAccountIsNamedOnlyToItsOwnValidToken(t *testing.T) {
	for _, tt := range []struct {
		name   string
		state  domain.UserAuthState
		status int
		code   string
	}{
		{"enabled", domain.UserAuthState{Enabled: true}, http.StatusOK, "username"},
		{"disabled", domain.UserAuthState{}, http.StatusForbidden, "account_disabled"},
		{"disabled with an outdated token", domain.UserAuthState{AuthVersion: 1}, http.StatusUnauthorized, "unauthorized"},
		{"deleted", domain.UserAuthState{Deleted: true}, http.StatusUnauthorized, "unauthorized"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := &authStateStore{state: tt.state}
			store.enabled = true
			_, issuer, now := newAdminContractRouter(t, &store.adminContractStore)
			router := NewRouter(RouterOptions{Config: configForTest(), Store: store, Tokens: issuer, Now: func() time.Time { return now }})
			response := accountRequest(router, http.MethodGet, "/api/v1/account/overview", adminAccessToken(t, issuer, uuid.New(), domain.RoleUser, now), "")
			if response.Code != tt.status || !strings.Contains(response.Body.String(), tt.code) {
				t.Fatalf("response = %d %s, want %d %s", response.Code, response.Body, tt.status, tt.code)
			}
		})
	}
}

func TestLoginNamesADisabledAccountOnlyAfterTheRightPassword(t *testing.T) {
	hash, err := auth.HashPassword("Aa123456")
	if err != nil {
		t.Fatal(err)
	}
	store := &authStateStore{}
	router, _, now := newAdminContractRouter(t, &store.adminContractStore)
	store.phoneUser = domain.User{ID: uuid.New(), Email: "alice@example.test", Role: string(domain.RoleUser), DisabledAt: &now}
	store.phoneHash = hash
	for password, want := range map[string]string{"Aa123456": "account_disabled", "Aa654321": "invalid_credentials"} {
		response := accountRequest(router, http.MethodPost, "/api/v1/auth/login", "", `{"identifier":"alice@example.test","password":"`+password+`"}`)
		if !strings.Contains(response.Body.String(), want) || len(store.refreshes) != 0 {
			t.Errorf("login = %d %s, want %s", response.Code, response.Body, want)
		}
	}
}

func TestRefreshNamesADisabledAccount(t *testing.T) {
	store := &authStateStore{}
	_, issuer, now := newAdminContractRouter(t, &store.adminContractStore)
	router := NewRouter(RouterOptions{Config: configForTest(), Store: store, Tokens: issuer, Now: func() time.Time { return now }})
	response := accountRequest(router, http.MethodPost, "/api/v1/auth/refresh", "", `{"refresh_token":"`+strings.Repeat("a", 43)+`"}`)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "account_disabled") {
		t.Fatalf("response = %d %s", response.Code, response.Body)
	}
}
