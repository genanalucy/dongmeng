//go:build integration

package integration_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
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

// Every one of these requests also clears old counts, those of others included.
// Holding them while it waits for a count of its own is a deadlock as soon as
// the other one does the same, and one of the two people is turned away.
func TestAWaitingRequestHoldsNobodyElsesCount(t *testing.T) {
	f := newSignInFixture(t)
	old := f.now.Add(-2 * time.Hour)
	code := func(email string, key []byte) domain.CreateEmailSignInCodeParams {
		return domain.CreateEmailSignInCodeParams{Email: email, CodeHash: randomHash(), CodeSalt: randomHash(), EmailRateLimitKey: key, IPRateLimitKey: randomHash()}
	}
	for name, request := range map[string]struct {
		table string
		call  func(key []byte, now time.Time) error
	}{
		"password": {"email_verification_rate_limits", func(key []byte, now time.Time) error {
			return f.db.ReserveLoginAttempt(f.ctx, domain.LoginAttempt{AccountAndIP: key, Account: randomHash(), IP: randomHash()}, now)
		}},
		"email code": {"email_verification_rate_limits", func(key []byte, now time.Time) error {
			x := code(uuid.NewString()+"@example.test", key)
			x.Now, x.ExpiresAt = now, now.Add(time.Minute)
			return f.db.CreateEmailSignInCode(f.ctx, x)
		}},
		"registration": {"email_verification_rate_limits", func(key []byte, now time.Time) error {
			name := "u" + uuid.NewString()[:8]
			_, err := f.db.RequestRegistrationVerification(f.ctx, domain.CreateRegistrationVerificationParams{Username: name, Email: name + "@example.test", PasswordHash: f.hash,
				CodeHash: randomHash(), CodeSalt: randomHash(), EmailRateLimitKey: key, IPRateLimitKey: randomHash(), Now: now, ExpiresAt: now.Add(time.Minute)})
			return err
		}},
		"puzzle": {"captcha_rate_limits", func(key []byte, now time.Time) error { return f.db.ChargeCaptchaIssueWindow(f.ctx, key, now) }},
	} {
		t.Run(name, func(t *testing.T) {
			own := randomHash()
			for _, key := range [][]byte{own, randomHash(), randomHash()} {
				if err := request.call(key, old); err != nil {
					t.Fatal(err)
				}
			}
			free := func() (count int) {
				t.Helper()
				if err := f.raw.QueryRow(f.ctx, `SELECT count(*) FROM (SELECT 1 FROM `+request.table+` WHERE window_started_at=$1 AND key_hash<>$2 FOR UPDATE SKIP LOCKED) AS f`, old, own).Scan(&count); err != nil {
					t.Fatal(err)
				}
				return count
			}
			others := free()
			busy, err := f.raw.Begin(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = busy.Rollback(f.ctx) }()
			if _, err := busy.Exec(f.ctx, `SELECT 1 FROM `+request.table+` WHERE key_hash=$1 FOR UPDATE`, own); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() { result <- request.call(own, f.now) }()
			for waiting := false; !waiting; time.Sleep(5 * time.Millisecond) {
				if err := f.raw.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock')`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
			}
			if got := free(); others < 2 || got != others {
				t.Errorf("%d of %d old counts of others are free meanwhile", got, others)
			}
			if err := busy.Rollback(f.ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-result; err != nil {
				t.Fatal(err)
			}
			if left := free(); left != 0 {
				t.Errorf("%d old counts were not cleared", left)
			}
		})
	}
}
