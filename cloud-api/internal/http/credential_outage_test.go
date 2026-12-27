package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

type refreshOutageStore struct {
	adminContractStore
	rotateErr error
}

func (s *refreshOutageStore) RotateRefreshToken(context.Context, []byte, []byte, time.Time, time.Time) (domain.RefreshToken, domain.RefreshToken, error) {
	return domain.RefreshToken{}, domain.RefreshToken{}, s.rotateErr
}

// Apps sign the user out on a 401, so only a refused credential may answer
// one. A store outage has to stay a server error that the app retries.
func TestRefreshAnswers401OnlyForRefusedTokens(t *testing.T) {
	token := strings.Repeat("a", 43)
	for _, test := range []struct {
		name, token string
		err         error
		status      int
	}{
		{"refused", token, domain.ErrUnauthorized, http.StatusUnauthorized},
		{"unknown", token, domain.ErrNotFound, http.StatusUnauthorized},
		{"malformed", "short", nil, http.StatusUnauthorized},
		{"outage", token, errors.New("connection refused"), http.StatusInternalServerError},
		{"timeout", token, context.DeadlineExceeded, http.StatusInternalServerError},
	} {
		t.Run(test.name, func(t *testing.T) {
			handler := api{store: &refreshOutageStore{rotateErr: test.err}, now: time.Now}
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", strings.NewReader(`{"refresh_token":"`+test.token+`"}`))
			request.Header.Set("Content-Type", "application/json")
			handler.refresh(response, request)
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d", response.Code, test.status)
			}
		})
	}
}

func TestAccessCheckOutageIsNotASignOut(t *testing.T) {
	store := &adminContractStore{enabled: true, enabledErr: errors.New("connection refused")}
	router, issuer, now := newAdminContractRouter(t, store)
	token := adminAccessToken(t, issuer, uuid.New(), domain.RoleAdmin, now)
	if response := adminRequest(router, "/api/v1/admin/users", token); response.Code != http.StatusInternalServerError {
		t.Fatalf("outage status = %d", response.Code)
	}
	store.enabledErr = domain.ErrNotFound
	if response := adminRequest(router, "/api/v1/admin/users", token); response.Code != http.StatusUnauthorized {
		t.Fatalf("deleted account status = %d", response.Code)
	}
}
