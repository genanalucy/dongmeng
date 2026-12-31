package httpapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Somebody whose allowance is full again needs no entry: a new one would say
// the same. Keeping it for ten minutes meant that after 10,000 visitors in ten
// minutes everybody new was refused, however little the server had to do.
func TestManyVisitorsDoNotLockOutTheNextOne(t *testing.T) {
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	limiter := NewLimiter(10, 20)
	limiter.now = func() time.Time { return now }
	// 50 new people a second for ten minutes, far below what the server can do.
	refused := 0
	for person := range 30_000 {
		if person%50 == 0 {
			now = now.Add(time.Second)
		}
		if !limiter.allow(fmt.Sprintf("account:%d", person)) {
			refused++
		}
	}
	if refused > 0 {
		t.Fatalf("%d of 30000 people were refused on their first request", refused)
	}
	if len(limiter.visitors) > maxVisitors {
		t.Fatalf("the table grew to %d", len(limiter.visitors))
	}
}

// Making room must not hand somebody a fresh allowance early.
func TestMakingRoomDoesNotForgetWhoIsOverTheLimit(t *testing.T) {
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	limiter := NewLimiter(10, 20)
	limiter.now = func() time.Time { return now }
	for person := range maxVisitors - 1 {
		limiter.allow(fmt.Sprintf("account:%d", person))
	}
	now = now.Add(1500 * time.Millisecond) // the others are full again after 0.1 s
	for range 20 {
		if !limiter.allow("greedy") {
			t.Fatal("refused within the allowance")
		}
	}
	if limiter.allow("greedy") {
		t.Fatal("the allowance is not 20")
	}
	if !limiter.allow("newcomer") {
		t.Fatal("no room was made")
	}
	if limiter.allow("greedy") {
		t.Fatal("making room gave a new allowance to somebody over the limit")
	}
}

// A home gets a whole /64 of IPv6 addresses, 2^64 of them.
func TestOneIPv6NetworkHasOneAllowance(t *testing.T) {
	limiter := NewLimiter(0.0001, 3)
	served := limiter.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	ask := func(address string) int {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/languages", nil)
		request.RemoteAddr = "[" + address + "]:4711"
		answer := httptest.NewRecorder()
		served.ServeHTTP(answer, request)
		return answer.Code
	}
	for index := range 3 {
		if code := ask(fmt.Sprintf("2001:db8:1:1::%x", index+1)); code != http.StatusNoContent {
			t.Fatalf("request %d: %d", index, code)
		}
	}
	if code := ask("2001:db8:1:1::99"); code != http.StatusTooManyRequests {
		t.Fatalf("a fourth address of the same network got %d", code)
	}
	if code := ask("2001:db8:1:2::1"); code != http.StatusNoContent {
		t.Fatalf("another network got %d", code)
	}
}
