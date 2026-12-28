package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/config"
	"github.com/google/uuid"
)

func TestPeopleOnTheSameNetworkDoNotShareTheLimit(t *testing.T) {
	issuer := agentTestTokenIssuer()
	router := NewRouter(RouterOptions{
		Config: config.Config{Environment: "test", DatabaseTimeout: time.Second, RateLimitRPS: 0.001, RateLimitBurst: 10},
		Store:  &agentContractStore{}, Tokens: issuer, Now: func() time.Time { return agentTestNow },
	})
	// All requests come from one address. It answers whether one was let through.
	ask := func(authorization string) bool {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/nothing-here", nil)
		request.RemoteAddr = "198.51.100.7:4000"
		if authorization != "" {
			request.Header.Set("Authorization", authorization)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response.Code != http.StatusTooManyRequests
	}
	for person := range 5 {
		token, err := issuer.AccessToken(uuid.New(), "user", time.Hour, agentTestNow)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 10 {
			if !ask("Bearer " + token) {
				t.Fatalf("person %d, request %d was refused", person+1, i+1)
			}
		}
		if ask("Bearer " + token) {
			t.Fatalf("person %d has no limit", person+1)
		}
	}
	// Tokens that are made up, expired or missing all count for the address.
	expired, err := issuer.AccessToken(uuid.New(), "user", time.Minute, agentTestNow.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	allowed := 0
	for i := range 30 {
		if ask([]string{"", "Bearer made.up." + uuid.NewString(), "Bearer " + expired}[i%3]) {
			allowed++
		}
	}
	if allowed != 10 {
		t.Errorf("%d requests without a valid token were let through, want 10", allowed)
	}
}
