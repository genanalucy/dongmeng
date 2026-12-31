package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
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

// A new phone pulls up to 100 pages of history, one after the other. On a fast
// network that is more than the rate, so it is slowed down, not turned away.
func TestASignedInPhoneIsSlowedDownBeforeItIsRefused(t *testing.T) {
	limiter := NewLimiter(50, 5)
	limiter.Account = func(r *http.Request) string { return r.Header.Get("X-Account") }
	handler := limiter.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	send := func(ctx context.Context, account string) int {
		request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/history/sync/pull", nil)
		request.Header.Set("X-Account", account)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response.Code
	}

	started := time.Now()
	for page := range 40 {
		if code := send(context.Background(), "one phone"); code != http.StatusOK {
			t.Fatalf("page %d: status %d", page+1, code)
		}
	}
	// 5 at once, the other 35 at 50 a second.
	if took := time.Since(started); took < 650*time.Millisecond {
		t.Fatalf("40 pages took %v, the rate does not hold", took)
	}

	// Whoever sends everything at once still meets the limit: 5 at once and
	// what fits into a second of waiting.
	var passed, refused atomic.Int32
	var all sync.WaitGroup
	for range 200 {
		all.Add(1)
		go func() {
			defer all.Done()
			if send(context.Background(), "a flood") == http.StatusOK {
				passed.Add(1)
			} else {
				refused.Add(1)
			}
		}()
	}
	all.Wait()
	if passed.Load() < 55 || passed.Load() > 80 || refused.Load() == 0 {
		t.Fatalf("a flood of 200: %d passed, %d refused", passed.Load(), refused.Load())
	}

	// A phone that hangs up does not keep its place in the queue.
	ctx, hangUp := context.WithCancel(context.Background())
	hangUp()
	started = time.Now()
	for range 30 {
		send(ctx, "gone")
	}
	if took := time.Since(started); took > 200*time.Millisecond {
		t.Fatalf("requests nobody waits for took %v", took)
	}

	// Without an account nothing waits: guessing passwords is refused at once.
	started = time.Now()
	codes := map[int]int{}
	for range 30 {
		codes[send(context.Background(), "")]++
	}
	if codes[http.StatusTooManyRequests] < 15 || time.Since(started) > 200*time.Millisecond {
		t.Fatalf("without an account: %v in %v", codes, time.Since(started))
	}
}
