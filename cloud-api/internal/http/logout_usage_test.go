package httpapi

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/config"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

type logoutUsageStore struct {
	quotaTestStore
	revoked [][]byte
	usage   []domain.CreateUsageParams
	err     error
}

func (s *logoutUsageStore) RevokeRefreshToken(_ context.Context, hash []byte, _ time.Time) error {
	s.revoked = append(s.revoked, hash)
	return s.err
}

func (s *logoutUsageStore) CreateUsageRecord(_ context.Context, x domain.CreateUsageParams) error {
	s.usage = append(s.usage, x)
	return s.err
}

func logoutUsageRouter(store *logoutUsageStore) http.Handler {
	store.enabled = true
	cfg := config.Config{Environment: "test", DatabaseTimeout: time.Second, RateLimitRPS: 1000, RateLimitBurst: 1000}
	return NewRouter(RouterOptions{Config: cfg, Store: store, Tokens: agentTestTokenIssuer(), Now: func() time.Time { return agentTestNow }})
}

// Signing out needs a valid access token too; the app renews an expired one first.
func TestLogoutRevokesTheTokenItWasGiven(t *testing.T) {
	refresh, _, err := auth.RandomSecret(32)
	if err != nil {
		t.Fatal(err)
	}
	token := adminAccessToken(t, agentTestTokenIssuer(), uuid.New(), domain.RoleUser, agentTestNow)
	for _, tt := range []struct {
		name, token, body string
		err               error
		status            int
		revoked           int
	}{
		{"signed in", token, `{"refresh_token":"` + refresh + `"}`, nil, http.StatusNoContent, 1},
		{"not a token", token, `{"refresh_token":"x"}`, nil, http.StatusBadRequest, 0},
		{"nothing sent", token, `{}`, nil, http.StatusBadRequest, 0},
		{"access token expired", "", `{"refresh_token":"` + refresh + `"}`, nil, http.StatusUnauthorized, 0},
		{"database down", token, `{"refresh_token":"` + refresh + `"}`, errors.New("down"), http.StatusInternalServerError, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := &logoutUsageStore{err: tt.err}
			response := accountRequest(logoutUsageRouter(store), http.MethodPost, "/api/v1/auth/logout", tt.token, tt.body)
			if response.Code != tt.status || len(store.revoked) != tt.revoked {
				t.Fatalf("%d %s, %d revoked", response.Code, response.Body, len(store.revoked))
			}
			if tt.revoked == 1 && !bytes.Equal(store.revoked[0], auth.HashSecret(refresh)) {
				t.Fatal("another token was revoked")
			}
		})
	}
}

// Usage is filed under the account of the access token, and a repeated report
// is a conflict, never a second record.
func TestUsageBelongsToTheCaller(t *testing.T) {
	user, session := uuid.New(), uuid.New()
	token := adminAccessToken(t, agentTestTokenIssuer(), user, domain.RoleUser, agentTestNow)
	body := `{"session_id":"` + session.String() + `","audio_seconds":7,"characters":20}`
	for _, tt := range []struct {
		name, token, body string
		err               error
		status            int
	}{
		{"reported", token, body, nil, http.StatusCreated},
		{"reported again", token, body, domain.ErrConflict, http.StatusConflict},
		{"someone else's session", token, body, domain.ErrNotFound, http.StatusNotFound},
		{"below zero", token, strings.Replace(body, ":7", ":-7", 1), nil, http.StatusBadRequest},
		{"more than can be stored", token, strings.Replace(body, ":7", ":2147483648", 1), nil, http.StatusBadRequest},
		{"no session", token, `{"audio_seconds":7}`, nil, http.StatusBadRequest},
		{"signed out", "", body, nil, http.StatusUnauthorized},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := &logoutUsageStore{err: tt.err}
			response := accountRequest(logoutUsageRouter(store), http.MethodPost, "/api/v1/usage-records", tt.token, tt.body)
			if response.Code != tt.status {
				t.Fatalf("%d %s, want %d", response.Code, response.Body, tt.status)
			}
			if refused := tt.status == http.StatusBadRequest || tt.status == http.StatusUnauthorized; refused != (len(store.usage) == 0) {
				t.Fatalf("filed %v", store.usage)
			}
			if len(store.usage) == 1 && (store.usage[0].UserID != user || store.usage[0].SessionID != session || store.usage[0].AudioSeconds != 7 || store.usage[0].Characters != 20) {
				t.Fatalf("filed %+v", store.usage[0])
			}
		})
	}
}

// The database takes 1,024 characters; a longer key is refused before it.
func TestArtifactKeyIsNotTooLong(t *testing.T) {
	token := adminAccessToken(t, agentTestTokenIssuer(), uuid.New(), domain.RoleUser, agentTestNow)
	body := `{"consent_id":"` + uuid.NewString() + `","object_key":"` + strings.Repeat("k", 1025) + `"}`
	if response := accountRequest(logoutUsageRouter(&logoutUsageStore{}), http.MethodPost, "/api/v1/feedback/artifacts", token, body); response.Code != http.StatusBadRequest {
		t.Fatalf("%d %s", response.Code, response.Body)
	}
}
