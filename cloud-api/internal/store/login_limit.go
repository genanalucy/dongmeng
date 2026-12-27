package store

import (
	"context"
	"errors"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/jackc/pgx/v5"
)

// Login failures share this table with the email limits; the key hashes are
// separated by purpose.
const loginLimitTable = "email_verification_rate_limits"

func (p *Postgres) ReserveLoginAttempt(ctx context.Context, x domain.LoginAttempt, now time.Time) error {
	now = now.UTC()
	if len(x.AccountAndIP) == 0 || len(x.Account) == 0 || now.IsZero() {
		return domain.ErrInvalid
	}
	return p.tx(ctx, func(t pgx.Tx) error {
		if err := cleanupWindowedRateLimits(ctx, t, loginLimitTable, now); err != nil {
			return err
		}
		// Always in this order, so two attempts cannot deadlock.
		for _, limit := range []struct {
			kind    string
			key     []byte
			maximum int
		}{
			{"email", x.AccountAndIP, domain.LoginFailuresPerAccountAndIP},
			{"email", x.Account, domain.LoginFailuresPerAccount},
			{"ip", x.IP, domain.LoginFailuresPerIP},
		} {
			if len(limit.key) == 0 {
				continue
			}
			start, err := updateWindowedRateLimit(ctx, t, loginLimitTable, limit.kind, limit.key, limit.maximum, now)
			if errors.Is(err, domain.ErrRateLimited) {
				return domain.RateLimitedError{RetryAfterSeconds: captchaWindowRetryAfter(start, now)}
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (p *Postgres) ReleaseLoginAttempt(ctx context.Context, x domain.LoginAttempt) error {
	return p.tx(ctx, func(t pgx.Tx) error {
		if _, err := t.Exec(ctx, `DELETE FROM `+loginLimitTable+` WHERE key_type='email' AND key_hash=$1`, x.AccountAndIP); err != nil {
			return storeErr(err)
		}
		for _, bucket := range []struct {
			kind string
			key  []byte
		}{{"email", x.Account}, {"ip", x.IP}} {
			if _, err := t.Exec(ctx, `UPDATE `+loginLimitTable+` SET request_count=GREATEST(request_count-1,0) WHERE key_type=$1 AND key_hash=$2`, bucket.kind, bucket.key); err != nil {
				return storeErr(err)
			}
		}
		return nil
	})
}
