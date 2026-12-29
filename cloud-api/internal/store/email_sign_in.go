package store

import (
	"context"
	"errors"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/jackc/pgx/v5"
)

// CreateEmailSignInCode stores a new code for an address, replacing the
// previous one. It answers the same way whether or not the address has an
// account. Too many requests return a domain.RateLimitedError.
func (p *Postgres) CreateEmailSignInCode(ctx context.Context, x domain.CreateEmailSignInCodeParams) error {
	email, err := domain.ParseEmail(x.Email)
	if err != nil {
		return err
	}
	now := x.Now.UTC()
	if len(x.CodeHash) != 32 || len(x.CodeSalt) < 16 || len(x.EmailRateLimitKey) == 0 || len(x.IPRateLimitKey) == 0 || x.Now.IsZero() || !x.ExpiresAt.After(now) {
		return domain.ErrInvalid
	}
	return p.tx(ctx, func(t pgx.Tx) error {
		// Covers the first request for an address, when there is no row to lock.
		if _, err := t.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "email-sign-in:"+email.String()); err != nil {
			return storeErr(err)
		}
		var sentAt time.Time
		err := t.QueryRow(ctx, `SELECT sent_at FROM email_sign_in_codes WHERE email=$1 FOR UPDATE`, email.String()).Scan(&sentAt)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return storeErr(err)
		}
		if next := sentAt.Add(domain.EmailSignInResendDelay); err == nil && next.After(now) {
			return domain.RateLimitedError{RetryAfterSeconds: int((next.Sub(now) + time.Second - 1) / time.Second)}
		}
		for _, limit := range []struct {
			kind    string
			key     []byte
			maximum int
		}{{"email", x.EmailRateLimitKey, domain.EmailSignInPerHour}, {"ip", x.IPRateLimitKey, domain.EmailSignInIPPerHour}} {
			start, err := updateWindowedRateLimit(ctx, t, "email_verification_rate_limits", limit.kind, limit.key, limit.maximum, now)
			if errors.Is(err, domain.ErrRateLimited) {
				return domain.RateLimitedError{RetryAfterSeconds: captchaWindowRetryAfter(start, now)}
			}
			if err != nil {
				return err
			}
		}
		_, err = t.Exec(ctx, `INSERT INTO email_sign_in_codes(email,code_hash,code_salt,expires_at,attempt_count,sent_at) VALUES($1,$2,$3,$4,0,$5)
			ON CONFLICT(email) DO UPDATE SET code_hash=EXCLUDED.code_hash,code_salt=EXCLUDED.code_salt,expires_at=EXCLUDED.expires_at,attempt_count=0,sent_at=EXCLUDED.sent_at`,
			email.String(), x.CodeHash, x.CodeSalt, x.ExpiresAt.UTC(), now)
		if err != nil {
			return storeErr(err)
		}
		// Last, see cleanupWindowedRateLimits.
		if _, err := t.Exec(ctx, `DELETE FROM email_sign_in_codes WHERE email IN (SELECT email FROM email_sign_in_codes WHERE expires_at<=$1 ORDER BY expires_at LIMIT 100 FOR UPDATE SKIP LOCKED)`, now); err != nil {
			return storeErr(err)
		}
		return cleanupWindowedRateLimits(ctx, t, "email_verification_rate_limits", now)
	})
}

// DropEmailSignInCode removes a code that could not be delivered, so the
// address can ask again at once. A newer code is left alone.
func (p *Postgres) DropEmailSignInCode(ctx context.Context, email string, codeHash []byte) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM email_sign_in_codes WHERE email=$1 AND code_hash=$2`, email, codeHash)
	return storeErr(err)
}

// checkEmailCode counts one attempt against the address's code and reports
// whether it matched. The caller must commit a mismatch, or the attempt would
// not count, and must delete the code once it was used.
func checkEmailCode(ctx context.Context, t pgx.Tx, email, code string, pepper []byte, now time.Time) (bool, error) {
	var salt, hash []byte
	err := t.QueryRow(ctx, `UPDATE email_sign_in_codes SET attempt_count=attempt_count+1 WHERE email=$1 AND expires_at>$2 AND attempt_count<$3 RETURNING code_salt,code_hash`,
		email, now, domain.EmailSignInMaxAttempts).Scan(&salt, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, storeErr(err)
	}
	return verificationCodeMatches(pepper, salt, hash, code), nil
}

func deleteEmailCode(ctx context.Context, t pgx.Tx, email string) error {
	_, err := t.Exec(ctx, `DELETE FROM email_sign_in_codes WHERE email=$1`, email)
	return storeErr(err)
}

// EmailSignIn exchanges a code for the account of its address, creating the
// account with the usual 3-day trial when the address is new.
//
// Anyone can register with an address they do not own. So an existing account
// whose address was never verified also needs its password, once: without it
// the mailbox owner would land in somebody else's account.
func (p *Postgres) EmailSignIn(ctx context.Context, x domain.EmailSignInParams) (domain.EmailSignInResult, error) {
	var result domain.EmailSignInResult
	email, err := domain.ParseEmail(x.Email)
	if err != nil {
		return result, domain.ErrEmailCodeInvalid
	}
	if x.Code == "" || len(x.CodePepper) == 0 || x.Username == "" || x.Now.IsZero() {
		return result, domain.ErrInvalid
	}
	now := x.Now.UTC()
	// refused is returned after the transaction commits, so attempts count.
	var refused error
	err = p.tx(ctx, func(t pgx.Tx) error {
		ok, err := checkEmailCode(ctx, t, email.String(), x.Code, x.CodePepper, now)
		if err != nil {
			return err
		}
		if !ok {
			refused = domain.ErrEmailCodeInvalid
			return nil
		}
		var u domain.User
		var hash string
		var verifiedAt *time.Time
		err = t.QueryRow(ctx, `SELECT id,COALESCE(username,''),COALESCE(phone,''),email,role,created_at,auth_version,disabled_at,password_hash,email_verified_at FROM users WHERE email=$1 AND deleted_at IS NULL FOR UPDATE`, email.String()).
			Scan(&u.ID, &u.Username, &u.Phone, &u.Email, &u.Role, &u.CreatedAt, &u.AuthVersion, &u.DisabledAt, &hash, &verifiedAt)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			created, _, err := registerTx(ctx, t, domain.RegisterParams{Username: x.Username, Email: email.String(), PasswordHash: domain.EmailCodeAccountPasswordHash, Now: now})
			if err != nil {
				return err
			}
			u, result.Created = created, true
		case err != nil:
			return storeErr(err)
		case domain.Role(u.Role) != domain.RoleUser:
			// Administrators sign in with their password only.
			refused = domain.ErrEmailCodeInvalid
			return nil
		case verifiedAt == nil && x.Password == "":
			refused = domain.ErrPasswordRequired
			// The code was right: asking for the password costs no attempt.
			_, err := t.Exec(ctx, `UPDATE email_sign_in_codes SET attempt_count=attempt_count-1 WHERE email=$1`, email.String())
			return storeErr(err)
		case verifiedAt == nil:
			if valid, err := auth.VerifyPassword(hash, x.Password); err != nil || !valid {
				refused = domain.ErrUnauthorized
				return nil
			}
		}
		if err := deleteEmailCode(ctx, t, email.String()); err != nil {
			return err
		}
		if u.DisabledAt != nil {
			refused = domain.ErrAccountDisabled
			return nil
		}
		if verifiedAt == nil {
			if _, err := t.Exec(ctx, `UPDATE users SET email_verified_at=$2 WHERE id=$1`, u.ID, now); err != nil {
				return storeErr(err)
			}
		}
		result.User = u
		return nil
	})
	if err == nil {
		err = refused
	}
	if err != nil {
		return domain.EmailSignInResult{}, err
	}
	return result, nil
}
