//go:build integration

package integration_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
)

func TestLoginLimitCountsParallelGuessesAndForgivesARightPassword(t *testing.T) {
	f := newSignInFixture(t)
	attempt := func(account, network []byte) domain.LoginAttempt {
		return domain.LoginAttempt{AccountAndIP: randomHash(), Account: account, IP: network}
	}
	burst := func(count int, next func() domain.LoginAttempt, now time.Time) int {
		var admitted atomic.Int64
		var wait sync.WaitGroup
		for range count {
			wait.Add(1)
			go func() {
				defer wait.Done()
				err := f.db.ReserveLoginAttempt(f.ctx, next(), now)
				var limited domain.RateLimitedError
				switch {
				case err == nil:
					admitted.Add(1)
				case !errors.As(err, &limited) || limited.RetryAfterSeconds < 1 || limited.RetryAfterSeconds > 3600:
					t.Errorf("err = %v", err)
				}
			}()
		}
		wait.Wait()
		return int(admitted.Load())
	}

	one := attempt(randomHash(), randomHash())
	same := func() domain.LoginAttempt { return one }
	if got := burst(40, same, f.now); got != domain.LoginFailuresPerAccountAndIP {
		t.Fatalf("%d parallel guesses got through, want %d", got, domain.LoginFailuresPerAccountAndIP)
	}
	// The owner at home is not locked out by a stranger elsewhere.
	home := attempt(one.Account, randomHash())
	for range 3 * domain.LoginFailuresPerAccountAndIP {
		if err := f.db.ReserveLoginAttempt(f.ctx, home, f.now); err != nil {
			t.Fatalf("right passwords ran into the limit: %v", err)
		}
		if err := f.db.ReleaseLoginAttempt(f.ctx, home); err != nil {
			t.Fatal(err)
		}
	}
	if got := burst(5, same, f.now.Add(time.Hour)); got != 5 {
		t.Fatalf("an hour later %d of 5 got through", got)
	}

	account := randomHash()
	if got := burst(130, func() domain.LoginAttempt { return attempt(account, randomHash()) }, f.now); got != domain.LoginFailuresPerAccount {
		t.Fatalf("many networks, one account: %d got through", got)
	}
	network := randomHash()
	if got := burst(130, func() domain.LoginAttempt { return attempt(randomHash(), network) }, f.now); got != domain.LoginFailuresPerIP {
		t.Fatalf("one network, many accounts: %d got through", got)
	}
	if got := burst(130, func() domain.LoginAttempt { return attempt(randomHash(), nil) }, f.now); got != 130 {
		t.Fatalf("an unnamed network was limited: %d", got)
	}
}
