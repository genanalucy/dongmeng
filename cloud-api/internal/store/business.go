package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func storeErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return domain.ErrConflict
		case "22021":
			// Text with a zero byte: only a caller can have sent it.
			return domain.ErrInvalid
		}
	}
	return err
}

// ownerErr is storeErr for a row filed under another of the same user's: when
// that one is unknown or someone else's, it is missing.
func ownerErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return domain.ErrNotFound
	}
	return storeErr(err)
}
func (p *Postgres) tx(ctx context.Context, f func(pgx.Tx) error) error {
	if p == nil || p.pool == nil {
		return errors.New("postgres pool is not initialized")
	}
	t, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = t.Rollback(ctx) }()
	if err = f(t); err != nil {
		return err
	}
	return t.Commit(ctx)
}
func scanUser(row pgx.Row) (domain.User, error) {
	var u domain.User
	err := row.Scan(&u.ID, &u.Username, &u.Phone, &u.Email, &u.Role, &u.CreatedAt, &u.AuthVersion)
	u.Email = publicEmail(u.Email)
	return u, storeErr(err)
}

func publicEmail(email string) string {
	if domain.IsReservedEmail(email) {
		return ""
	}
	return email
}
func scanEnt(row pgx.Row) (domain.Entitlement, error) {
	var e domain.Entitlement
	err := row.Scan(&e.ID, &e.UserID, &e.Kind, &e.StartsAt, &e.ExpiresAt)
	return e, storeErr(err)
}

func registerTx(ctx context.Context, t pgx.Tx, x domain.RegisterParams) (domain.User, domain.Entitlement, error) {
	var u domain.User
	var e domain.Entitlement
	err := t.QueryRow(ctx, `INSERT INTO users(email,username,phone,password_hash) VALUES($1,NULLIF($2,''),NULLIF($3,''),$4) RETURNING id,COALESCE(username,''),COALESCE(phone,''),email,role,created_at,auth_version`, x.Email, x.Username, x.Phone, x.PasswordHash).Scan(&u.ID, &u.Username, &u.Phone, &u.Email, &u.Role, &u.CreatedAt, &u.AuthVersion)
	if err != nil {
		return u, e, storeErr(err)
	}
	err = t.QueryRow(ctx, `INSERT INTO entitlements(user_id,kind,starts_at,expires_at) VALUES($1,'trial',$2::timestamptz,$2::timestamptz+interval '3 days') RETURNING id,user_id,kind,starts_at,expires_at`, u.ID, x.Now.UTC()).Scan(&e.ID, &e.UserID, &e.Kind, &e.StartsAt, &e.ExpiresAt)
	return u, e, storeErr(err)
}

func (p *Postgres) Register(ctx context.Context, x domain.RegisterParams) (domain.User, domain.Entitlement, error) {
	var u domain.User
	var e domain.Entitlement
	err := p.tx(ctx, func(t pgx.Tx) error {
		var err error
		u, e, err = registerTx(ctx, t, x)
		return err
	})
	return u, e, err
}

func scanRegistrationVerification(row pgx.Row) (domain.RegistrationVerification, error) {
	var verification domain.RegistrationVerification
	err := row.Scan(&verification.ID, &verification.ReservationID, &verification.Username, &verification.Email, &verification.PasswordHash, &verification.CodeHash, &verification.CodeSalt, &verification.ExpiresAt, &verification.AttemptCount, &verification.SentAt, &verification.CreatedAt, &verification.UpdatedAt)
	return verification, storeErr(err)
}

func (p *Postgres) RequestRegistrationVerification(ctx context.Context, x domain.CreateRegistrationVerificationParams) (domain.RegistrationVerification, error) {
	var verification domain.RegistrationVerification
	username, err := domain.ParseUsername(x.Username)
	if err != nil {
		return verification, err
	}
	email, err := domain.ParseEmail(x.Email)
	if err != nil {
		return verification, err
	}
	now := x.Now.UTC()
	if x.PasswordHash == "" || len(x.CodeHash) == 0 || len(x.CodeSalt) == 0 || len(x.EmailRateLimitKey) == 0 || len(x.IPRateLimitKey) == 0 || now.IsZero() || !x.ExpiresAt.After(now) {
		return verification, domain.ErrInvalid
	}
	err = p.tx(ctx, func(t pgx.Tx) error {
		// The advisory lock covers the no-row case, where SELECT FOR UPDATE alone
		// cannot serialize concurrent first requests for the same email.
		if _, err := t.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, email.String()); err != nil {
			return storeErr(err)
		}
		if err := updateRegistrationRateLimit(ctx, t, "email", x.EmailRateLimitKey, 5, now); err != nil {
			return err
		}
		if err := updateRegistrationRateLimit(ctx, t, "ip", x.IPRateLimitKey, 20, now); err != nil {
			return err
		}
		var sentAt time.Time
		err := t.QueryRow(ctx, `SELECT sent_at FROM registration_verifications WHERE email=$1 FOR UPDATE`, email.String()).Scan(&sentAt)
		if err == nil && sentAt.Add(time.Minute).After(now) {
			return domain.ErrRegistrationVerificationFailed
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return storeErr(err)
		}
		var exists bool
		if err := t.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE (email=$1 OR username=$2) AND disabled_at IS NULL)`, email.String(), username.String()).Scan(&exists); err != nil {
			return storeErr(err)
		}
		if exists {
			return domain.ErrConflict
		}
		created, err := scanRegistrationVerification(t.QueryRow(ctx, `INSERT INTO registration_verifications(reservation_id,username,email,password_hash,code_hash,code_salt,expires_at,attempt_count,sent_at,created_at,updated_at)
			VALUES(gen_random_uuid(),$1,$2,$3,$4,$5,$6,0,$7,$7,$7)
			ON CONFLICT(email) DO UPDATE SET reservation_id=gen_random_uuid(),username=EXCLUDED.username,password_hash=EXCLUDED.password_hash,code_hash=EXCLUDED.code_hash,code_salt=EXCLUDED.code_salt,expires_at=EXCLUDED.expires_at,attempt_count=0,sent_at=EXCLUDED.sent_at,updated_at=EXCLUDED.updated_at
			RETURNING id,reservation_id,username,email,password_hash,code_hash,code_salt,expires_at,attempt_count,sent_at,created_at,updated_at`, username.String(), email.String(), x.PasswordHash, x.CodeHash, x.CodeSalt, x.ExpiresAt.UTC(), now))
		if err != nil {
			return err
		}
		verification = created
		// Public request traffic performs bounded, idempotent cleanup for both
		// hashed key types. The expiry index keeps this query efficient without
		// a daemon.
		return cleanupWindowedRateLimits(ctx, t, "email_verification_rate_limits", now)
	})
	return verification, err
}

func verificationCodeMatches(pepper, salt, expected []byte, code string) bool {
	if len(pepper) == 0 || len(salt) == 0 || len(expected) == 0 {
		return false
	}
	mac := hmac.New(sha256.New, pepper)
	_, _ = mac.Write(salt)
	_, _ = mac.Write([]byte(code))
	return subtle.ConstantTimeCompare(expected, mac.Sum(nil)) == 1
}

func (p *Postgres) ConfirmRegistrationVerification(ctx context.Context, x domain.ConfirmRegistrationVerificationParams) (domain.RegisterParams, error) {
	var registration domain.RegisterParams
	email, err := domain.ParseEmail(x.Email)
	if err != nil {
		return registration, domain.ErrRegistrationVerificationFailed
	}
	now := x.Now.UTC()
	if x.Code == "" || len(x.CodePepper) == 0 || len(x.EmailRateLimitKey) == 0 || now.IsZero() {
		return registration, domain.ErrRegistrationVerificationFailed
	}
	failed := false
	err = p.tx(ctx, func(t pgx.Tx) error {
		verification, err := scanRegistrationVerification(t.QueryRow(ctx, `SELECT id,reservation_id,username,email,password_hash,code_hash,code_salt,expires_at,attempt_count,sent_at,created_at,updated_at FROM registration_verifications WHERE email=$1 FOR UPDATE`, email.String()))
		if err != nil {
			failed = true
			return nil
		}
		if !verification.ExpiresAt.After(now) || verification.AttemptCount >= 5 {
			if _, err := t.Exec(ctx, `DELETE FROM registration_verifications WHERE id=$1`, verification.ID); err != nil {
				return storeErr(err)
			}
			failed = true
			return nil
		}
		if err := t.QueryRow(ctx, `UPDATE registration_verifications SET attempt_count=attempt_count+1,updated_at=$2 WHERE id=$1 RETURNING attempt_count`, verification.ID, now).Scan(&verification.AttemptCount); err != nil {
			return storeErr(err)
		}
		if !verificationCodeMatches(x.CodePepper, verification.CodeSalt, verification.CodeHash, x.Code) {
			if verification.AttemptCount >= 5 {
				if _, err := t.Exec(ctx, `DELETE FROM registration_verifications WHERE id=$1`, verification.ID); err != nil {
					return storeErr(err)
				}
			}
			failed = true
			return nil
		}
		registration = domain.RegisterParams{Username: verification.Username, Email: verification.Email, PasswordHash: verification.PasswordHash, Now: now}
		if _, _, err := registerTx(ctx, t, registration); err != nil {
			return err
		}
		if _, err := t.Exec(ctx, `DELETE FROM registration_verifications WHERE id=$1`, verification.ID); err != nil {
			return storeErr(err)
		}
		// A completed email is no longer rate-limited. The IP bucket is deliberately
		// retained until fixed-window cleanup so confirmation cannot bypass IP limits.
		if _, err := t.Exec(ctx, `DELETE FROM email_verification_rate_limits WHERE key_type='email' AND key_hash=$1`, x.EmailRateLimitKey); err != nil {
			return storeErr(err)
		}
		return nil
	})
	if err != nil {
		return domain.RegisterParams{}, err
	}
	if failed {
		return domain.RegisterParams{}, domain.ErrRegistrationVerificationFailed
	}
	return registration, nil
}

func (p *Postgres) InvalidateRegistrationVerification(ctx context.Context, x domain.InvalidateRegistrationVerificationParams) error {
	parsedEmail, err := domain.ParseEmail(x.Email)
	if err != nil || x.ReservationID == uuid.Nil || x.Now.IsZero() {
		return domain.ErrInvalid
	}
	_, err = p.pool.Exec(ctx, `DELETE FROM registration_verifications WHERE reservation_id=$1 AND email=$2`, x.ReservationID, parsedEmail.String())
	return storeErr(err)
}

func (p *Postgres) CleanupRegistrationVerificationRateLimits(ctx context.Context, now time.Time) error {
	if now.IsZero() {
		return domain.ErrInvalid
	}
	// Both hashed key types share the same fixed one-hour retention period.
	_, err := p.pool.Exec(ctx, `DELETE FROM email_verification_rate_limits WHERE window_started_at <= $1::timestamptz - interval '1 hour'`, now.UTC())
	return storeErr(err)
}

// UserByEmail, UserByPhone and UserByUsername also return disabled accounts,
// with DisabledAt set: login names the reason, but only after the password
// matched. Deleted accounts are never found.
func (p *Postgres) UserByEmail(ctx context.Context, email string) (domain.User, string, error) {
	var u domain.User
	var hash string
	err := p.pool.QueryRow(ctx, `SELECT id,COALESCE(username,''),COALESCE(phone,''),email,role,created_at,password_hash,auth_version,disabled_at FROM users WHERE email=$1 AND deleted_at IS NULL`, email).Scan(&u.ID, &u.Username, &u.Phone, &u.Email, &u.Role, &u.CreatedAt, &hash, &u.AuthVersion, &u.DisabledAt)
	u.Email = publicEmail(u.Email)
	return u, hash, storeErr(err)
}
func (p *Postgres) UserByPhone(ctx context.Context, phone string) (domain.User, string, error) {
	var u domain.User
	var hash string
	err := p.pool.QueryRow(ctx, `SELECT id,COALESCE(username,''),phone,role,created_at,password_hash,auth_version,disabled_at FROM users WHERE phone=$1 AND deleted_at IS NULL`, phone).Scan(&u.ID, &u.Username, &u.Phone, &u.Role, &u.CreatedAt, &hash, &u.AuthVersion, &u.DisabledAt)
	return u, hash, storeErr(err)
}
func (p *Postgres) UserByUsername(ctx context.Context, username string) (domain.User, string, error) {
	var u domain.User
	var hash string
	err := p.pool.QueryRow(ctx, `SELECT id,username,COALESCE(phone,''),email,role,created_at,password_hash,auth_version,disabled_at FROM users WHERE username=$1 AND deleted_at IS NULL`, username).Scan(&u.ID, &u.Username, &u.Phone, &u.Email, &u.Role, &u.CreatedAt, &hash, &u.AuthVersion, &u.DisabledAt)
	u.Email = publicEmail(u.Email)
	return u, hash, storeErr(err)
}
func (p *Postgres) UserByID(ctx context.Context, id uuid.UUID) (domain.User, error) {
	return scanUser(p.pool.QueryRow(ctx, `SELECT id,COALESCE(username,''),COALESCE(phone,''),email,role,created_at,auth_version FROM users WHERE id=$1`, id))
}

// ActiveEntitlement resolves the user's currently active entitlement. An
// absent row is the product state "this user holds no entitlement", not a
// missing referenced entity, so it reports domain.ErrNoEntitlement like
// every other implementation of the EntitlementStore contract instead of
// the generic not-found error.
func (p *Postgres) ActiveEntitlement(ctx context.Context, id uuid.UUID, now time.Time) (domain.Entitlement, error) {
	entitlement, err := scanEnt(p.pool.QueryRow(ctx, `SELECT id,user_id,kind,starts_at,expires_at FROM entitlements WHERE user_id=$1 AND revoked_at IS NULL AND starts_at<=$2 AND expires_at>$2 ORDER BY expires_at DESC,id DESC LIMIT 1`, id, now.UTC()))
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Entitlement{}, domain.ErrNoEntitlement
	}
	return entitlement, err
}
func (p *Postgres) CreateRefreshToken(ctx context.Context, x domain.CreateRefreshParams) (domain.RefreshToken, error) {
	var r domain.RefreshToken
	err := p.pool.QueryRow(ctx, `INSERT INTO refresh_tokens(user_id,family_id,token_hash,expires_at) VALUES($1,$2,$3,$4) RETURNING id,user_id,family_id,token_hash,expires_at,revoked_at,replaced_by_id`, x.UserID, x.FamilyID, x.Hash, x.ExpiresAt.UTC()).Scan(&r.ID, &r.UserID, &r.FamilyID, &r.TokenHash, &r.ExpiresAt, &r.RevokedAt, &r.ReplacedByID)
	return r, storeErr(err)
}
func (p *Postgres) RotateRefreshToken(ctx context.Context, oldHash, newHash []byte, now, expires time.Time) (domain.RefreshToken, domain.RefreshToken, error) {
	var old, next domain.RefreshToken
	replayed := false
	err := p.tx(ctx, func(t pgx.Tx) error {
		err := t.QueryRow(ctx, `SELECT id,user_id,family_id,token_hash,expires_at,revoked_at,replaced_by_id FROM refresh_tokens WHERE token_hash=$1 FOR UPDATE`, oldHash).Scan(&old.ID, &old.UserID, &old.FamilyID, &old.TokenHash, &old.ExpiresAt, &old.RevokedAt, &old.ReplacedByID)
		if err != nil {
			return storeErr(err)
		}
		retry := false
		if old.RevokedAt != nil && old.ReplacedByID != nil {
			var unused domain.RefreshToken
			err := t.QueryRow(ctx, `SELECT id,user_id,family_id,token_hash,expires_at,revoked_at,replaced_by_id FROM refresh_tokens WHERE id=$1 FOR UPDATE`, *old.ReplacedByID).Scan(&unused.ID, &unused.UserID, &unused.FamilyID, &unused.TokenHash, &unused.ExpiresAt, &unused.RevokedAt, &unused.ReplacedByID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			retry = err == nil && old.RetryableAt(now, unused)
		}
		if !retry && (old.RevokedAt != nil || !old.ExpiresAt.After(now)) {
			if _, err := t.Exec(ctx, `UPDATE refresh_tokens SET revoked_at=COALESCE(revoked_at,GREATEST($2::timestamptz,created_at)) WHERE family_id=$1`, old.FamilyID, now.UTC()); err != nil {
				return err
			}
			replayed = true
			return nil // commit revocation; return the denial after commit.
		}
		// A disabled account keeps its token: nothing rotates, and the caller
		// learns why instead of being told to sign in again.
		var disabled, deleted bool
		var role string
		if err := t.QueryRow(ctx, `SELECT disabled_at IS NOT NULL,deleted_at IS NOT NULL,role FROM users WHERE id=$1`, old.UserID).Scan(&disabled, &deleted, &role); err != nil {
			return storeErr(err)
		}
		if deleted {
			return domain.ErrUnauthorized
		}
		if disabled {
			return domain.ErrAccountDisabled
		}
		if limit := now.Add(domain.AdminRefreshTTL); domain.Role(role).IsAdmin() && expires.After(limit) {
			expires = limit
		}
		// The replacement stays linked to the device that held the old token.
		err = t.QueryRow(ctx, `INSERT INTO refresh_tokens(user_id,family_id,token_hash,expires_at,install_id) VALUES($1,$2,$3,$4,(SELECT install_id FROM refresh_tokens WHERE id=$5)) RETURNING id,user_id,family_id,token_hash,expires_at,revoked_at,replaced_by_id`, old.UserID, old.FamilyID, newHash, expires.UTC(), old.ID).Scan(&next.ID, &next.UserID, &next.FamilyID, &next.TokenHash, &next.ExpiresAt, &next.RevokedAt, &next.ReplacedByID)
		if err != nil {
			return storeErr(err)
		}
		if retry {
			// The answer carrying this replacement was lost. It stays without a
			// link, so presenting it later still revokes the family.
			if _, err := t.Exec(ctx, `UPDATE refresh_tokens SET revoked_at=GREATEST($2,created_at) WHERE id=$1`, *old.ReplacedByID, now.UTC()); err != nil {
				return storeErr(err)
			}
		} else {
			old.RevokedAt = &now
		}
		_, err = t.Exec(ctx, `UPDATE refresh_tokens SET revoked_at=GREATEST($2::timestamptz,created_at),replaced_by_id=$3 WHERE id=$1`, old.ID, old.RevokedAt.UTC(), next.ID)
		old.ReplacedByID = &next.ID
		return storeErr(err)
	})
	if err == nil && replayed {
		return old, domain.RefreshToken{}, domain.ErrUnauthorized
	}
	return old, next, err
}
func (p *Postgres) RevokeRefreshToken(ctx context.Context, hash []byte, now time.Time) error {
	return p.tx(ctx, func(t pgx.Tx) error {
		var family uuid.UUID
		err := t.QueryRow(ctx, `SELECT family_id FROM refresh_tokens WHERE token_hash=$1 FOR UPDATE`, hash).Scan(&family)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = t.Exec(ctx, `UPDATE refresh_tokens SET revoked_at=COALESCE(revoked_at,GREATEST($2::timestamptz,created_at)) WHERE family_id=$1`, family, now.UTC())
		return err
	})
}
func (p *Postgres) RedeemCode(ctx context.Context, user uuid.UUID, hash []byte, now time.Time) (domain.Entitlement, error) {
	var e domain.Entitlement
	err := p.tx(ctx, func(t pgx.Tx) error {
		var codeID uuid.UUID
		var shared bool
		var expiresAt *time.Time
		// SHARE permits parallel accounts but serializes campaign disablement
		// against successful claims. Hashes remain the only code material here.
		err := t.QueryRow(ctx, `SELECT rc.id,rc.shared,rc.claim_expires_at FROM redemption_codes rc JOIN code_batches cb ON cb.id=rc.batch_id WHERE rc.code_hash=$1 AND cb.disabled_at IS NULL FOR SHARE OF cb`, hash).Scan(&codeID, &shared, &expiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrConflict
		}
		if err != nil {
			return err
		}
		if shared {
			if expiresAt == nil || !now.Before(*expiresAt) {
				return domain.ErrConflict
			}
			if err := t.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 AND disabled_at IS NULL FOR UPDATE`, user).Scan(new(uuid.UUID)); err != nil {
				return storeErr(err)
			}
			// Recheck the database wall clock after lock waits: a request
			// queued before the deadline must not claim after it has passed.
			var withinDeadline bool
			if err := t.QueryRow(ctx, `SELECT $1::timestamptz > GREATEST($2::timestamptz,clock_timestamp())`, *expiresAt, now.UTC()).Scan(&withinDeadline); err != nil {
				return err
			}
			if !withinDeadline {
				return domain.ErrConflict
			}
			var claimed bool
			if err := t.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM redemption_claims WHERE code_id=$1 AND user_id=$2)`, codeID, user).Scan(&claimed); err != nil {
				return err
			}
			if claimed {
				return domain.ErrConflict
			}
			// Shared invitations grant immediate access for 365 days; existing
			// entitlements are neither revoked nor used to postpone the grant.
			if err := t.QueryRow(ctx, `INSERT INTO entitlements(user_id,kind,starts_at,expires_at) VALUES($1,'package',$2,$2::timestamptz+interval '365 days') RETURNING id,user_id,kind,starts_at,expires_at`, user, now.UTC()).Scan(&e.ID, &e.UserID, &e.Kind, &e.StartsAt, &e.ExpiresAt); err != nil {
				return err
			}
			_, err := t.Exec(ctx, `INSERT INTO redemption_claims(code_id,user_id,entitlement_id,claimed_at) VALUES($1,$2,$3,$4)`, codeID, user, e.ID, now.UTC())
			return storeErr(err)
		}
		// Two codes redeemed at once must follow each other, not overlap.
		if err := t.QueryRow(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, user).Scan(new(uuid.UUID)); err != nil {
			return storeErr(err)
		}
		var batch uuid.UUID
		var days int
		err = t.QueryRow(ctx, `UPDATE redemption_codes rc SET redeemed_by=$2,redeemed_at=GREATEST($3::timestamptz,rc.created_at) FROM code_batches cb WHERE rc.code_hash=$1 AND rc.redeemed_at IS NULL AND cb.id=rc.batch_id AND cb.disabled_at IS NULL RETURNING rc.batch_id`, hash, user, now.UTC()).Scan(&batch)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrConflict
		}
		if err != nil {
			return err
		}
		if err = t.QueryRow(ctx, `SELECT duration_days FROM code_batches WHERE id=$1`, batch).Scan(&days); err != nil {
			return err
		}
		err = t.QueryRow(ctx, `WITH start AS (SELECT GREATEST($2::timestamptz,COALESCE((SELECT max(expires_at) FROM entitlements WHERE user_id=$1 AND revoked_at IS NULL),$2::timestamptz)) AS at) INSERT INTO entitlements(user_id,kind,starts_at,expires_at) SELECT $1,'package',at,at+interval '365 days' FROM start RETURNING id,user_id,kind,starts_at,expires_at`, user, now.UTC()).Scan(&e.ID, &e.UserID, &e.Kind, &e.StartsAt, &e.ExpiresAt)
		return storeErr(err)
	})
	return e, err
}
func (p *Postgres) CreateSession(ctx context.Context, s domain.TranslationSession, now time.Time) error {
	// The raw creation path performs no concurrency governance; the product
	// limit is enforced only through CreateAuthorizedTranslationSessionWithLimit.
	return p.createSessionWithLimit(ctx, s, now, math.MaxInt32)
}

// lockUserSessionArbitration takes the per-user transaction advisory lock that
// serializes translation-session governance for one user. Session creation,
// user disablement, and entitlement revocation must all take this lock first,
// before any row locks, so their read/terminate/persist sequences cannot
// interleave (a disable could otherwise commit its terminal scan between a
// creation's entitlement check and its insert) and so a single fixed lock
// order (advisory lock, then users, then entitlements, then
// translation_sessions rows) prevents deadlocks between these paths.
func lockUserSessionArbitration(ctx context.Context, t pgx.Tx, user uuid.UUID) error {
	_, err := t.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`, user)
	return err
}

// createSessionWithLimit atomically governs the per-user active-session count.
// Under the per-user transaction advisory lock it upserts the device, counts
// the user's still-active sessions (expiry past `now` is ignored), ends the
// oldest ones in the stable (created_at, id) order (the requesting device's own
// first, and among them grants that never carried audio) with the device-replacement
// termination reason whenever the limit would be exceeded, and inserts the new
// session behind an ownership-and-activity re-check of both its entitlement
// and the owner still being enabled. A failure anywhere rolls the whole
// arbitration back, so a persisted failure can never end an old session
// without also creating the replacement grant, and a grant can never be
// returned for a user whose disablement or entitlement revocation already
// committed.
func (p *Postgres) createSessionWithLimit(ctx context.Context, s domain.TranslationSession, now time.Time, limit int) error {
	return p.tx(ctx, func(t pgx.Tx) error {
		// Transaction-scoped advisory locking serializes the
		// read/count/replace/insert sequence per user without imposing a
		// global session lock; DisableUser and entitlement revocation share
		// the same lock (see lockUserSessionArbitration).
		if err := lockUserSessionArbitration(ctx, t, s.UserID); err != nil {
			return err
		}
		if _, err := t.Exec(ctx, `INSERT INTO user_devices(user_id,install_id,last_seen_at) VALUES($1,$2,$3) ON CONFLICT(user_id,install_id) DO UPDATE SET last_seen_at=EXCLUDED.last_seen_at`, s.UserID, s.InstallID, now.UTC()); err != nil {
			return storeErr(err)
		}
		var active int
		if err := t.QueryRow(ctx, `SELECT count(*) FROM translation_sessions WHERE user_id=$1 AND expires_at>$2 AND ended_at IS NULL AND revoked_at IS NULL`, s.UserID, now.UTC()).Scan(&active); err != nil {
			return err
		}
		if replace := active - limit + 1; replace > 0 {
			// When the answer to a creation is lost, the device asks again and
			// the first grant is never used. That one goes before the session
			// the same device is still speaking in. After that its own session
			// goes: a phone that connects again after a break must not end the
			// translation on the user's other phone.
			tag, err := t.Exec(ctx, `UPDATE translation_sessions SET ended_at=GREATEST($3::timestamptz,created_at), termination_reason=$4 WHERE id IN (SELECT s.id FROM translation_sessions s WHERE s.user_id=$1 AND s.expires_at>$2 AND s.ended_at IS NULL AND s.revoked_at IS NULL ORDER BY (s.install_id=$6 AND NOT EXISTS(SELECT 1 FROM translation_session_audio a WHERE a.session_id=s.id)) DESC,(s.install_id=$6) DESC,s.created_at,s.id LIMIT $5)`, s.UserID, now.UTC(), now.UTC(), string(domain.TerminationReplacedByDevice), replace, s.InstallID)
			if err != nil {
				return storeErr(err)
			}
			if tag.RowsAffected() != int64(replace) {
				return domain.ErrConflict
			}
		}
		// The insert re-checks both governance preconditions in the same
		// statement, so even a path that skipped the advisory lock could not
		// persist a session for a disabled owner or an inactive entitlement.
		tag, err := t.Exec(ctx, `INSERT INTO translation_sessions(id,user_id,entitlement_id,install_id,jti,expires_at,created_at,source_language,target_language) SELECT $1,$2,$3,$4,$5,$6,$7,NULLIF($9,''),NULLIF($10,'') WHERE EXISTS(SELECT 1 FROM users WHERE id=$2 AND disabled_at IS NULL) AND EXISTS(SELECT 1 FROM entitlements WHERE id=$3 AND user_id=$2 AND revoked_at IS NULL AND starts_at<=$8 AND expires_at>$8)`, s.ID, s.UserID, s.EntitlementID, s.InstallID, s.JTI, s.ExpiresAt.UTC(), now.UTC(), now.UTC(), s.SourceLanguage, s.TargetLanguage)
		if err != nil {
			return storeErr(err)
		}
		if tag.RowsAffected() != 1 {
			// Distinguish the arbitration failures so callers keep their
			// existing error semantics: a disabled owner is an authorization
			// failure, while a missing or inactive entitlement keeps
			// no-entitlement.
			var enabled bool
			if err := t.QueryRow(ctx, `SELECT disabled_at IS NULL FROM users WHERE id=$1`, s.UserID).Scan(&enabled); err != nil {
				return storeErr(err)
			}
			if !enabled {
				return domain.ErrUnauthorized
			}
			return domain.ErrNoEntitlement
		}
		return nil
	})
}
func (p *Postgres) CreateUsageRecord(ctx context.Context, x domain.CreateUsageParams) error {
	tag, err := p.pool.Exec(ctx, `INSERT INTO usage_records(user_id,session_id,audio_seconds,characters,created_at) VALUES($1,$2,$3,$4,$5)`, x.UserID, x.SessionID, x.AudioSeconds, x.Characters, x.Now.UTC())
	if err != nil {
		return ownerErr(err)
	}
	if tag.RowsAffected() != 1 {
		return domain.ErrNotFound
	}
	return nil
}
func (p *Postgres) CreateFeedbackConsent(ctx context.Context, user uuid.UUID, granted bool, now time.Time) (domain.FeedbackConsent, error) {
	var c domain.FeedbackConsent
	err := p.pool.QueryRow(ctx, `INSERT INTO feedback_consents(user_id,granted,created_at) VALUES($1,$2,$3) RETURNING id,user_id,granted,created_at`, user, granted, now.UTC()).Scan(&c.ID, &c.UserID, &c.Granted, &c.CreatedAt)
	return c, storeErr(err)
}
func (p *Postgres) CreateFeedbackArtifact(ctx context.Context, x domain.CreateArtifactParams) (domain.FeedbackArtifact, error) {
	var a domain.FeedbackArtifact
	err := p.pool.QueryRow(ctx, `INSERT INTO feedback_artifacts(user_id,consent_id,object_key,expires_at,created_at) VALUES($1,$2,$3,$4,$5) RETURNING id,user_id,consent_id,object_key,expires_at,created_at`, x.UserID, x.ConsentID, x.ObjectKey, x.ExpiresAt.UTC(), x.Now.UTC()).Scan(&a.ID, &a.UserID, &a.ConsentID, &a.ObjectKey, &a.ExpiresAt, &a.CreatedAt)
	return a, ownerErr(err)
}
func (p *Postgres) FeedbackArtifact(ctx context.Context, user, id uuid.UUID) (domain.FeedbackArtifact, error) {
	var a domain.FeedbackArtifact
	err := p.pool.QueryRow(ctx, `SELECT id,user_id,consent_id,object_key,expires_at,created_at FROM feedback_artifacts WHERE id=$1 AND user_id=$2`, id, user).Scan(&a.ID, &a.UserID, &a.ConsentID, &a.ObjectKey, &a.ExpiresAt, &a.CreatedAt)
	return a, storeErr(err)
}
func (p *Postgres) ListUsers(ctx context.Context, search string, limit, offset int) ([]domain.User, error) {
	rows, err := p.query(ctx, `SELECT id,COALESCE(username,''),COALESCE(phone,''),email,role,created_at,disabled_at FROM users WHERE $1='' OR email ILIKE '%' || $1 || '%' OR username ILIKE '%' || $1 || '%' OR id::text=$1 ORDER BY created_at DESC,id DESC LIMIT $2 OFFSET $3`, search, limit, offset)
	if err != nil {
		return nil, storeErr(err)
	}
	defer rows.Close()
	out := []domain.User{}
	for rows.Next() {
		var user domain.User
		if err := rows.Scan(&user.ID, &user.Username, &user.Phone, &user.Email, &user.Role, &user.CreatedAt, &user.DisabledAt); err != nil {
			return nil, storeErr(err)
		}
		user.Email = publicEmail(user.Email)
		out = append(out, user)
	}
	return out, storeErr(rows.Err())
}
func (p *Postgres) ListTranslationSessions(ctx context.Context, user uuid.UUID, limit, offset int) ([]domain.TranslationSession, error) {
	rows, err := p.pool.Query(ctx, `SELECT id,user_id,entitlement_id,install_id,jti,expires_at,created_at,ended_at,revoked_at,COALESCE(termination_reason,'') FROM translation_sessions WHERE user_id=$1 ORDER BY expires_at DESC,id DESC LIMIT $2 OFFSET $3`, user, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.TranslationSession{}
	for rows.Next() {
		var v domain.TranslationSession
		if err := rows.Scan(&v.ID, &v.UserID, &v.EntitlementID, &v.InstallID, &v.JTI, &v.ExpiresAt, &v.CreatedAt, &v.EndedAt, &v.RevokedAt, &v.TerminationReason); err != nil {
			return nil, storeErr(err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (p *Postgres) ListEntitlements(ctx context.Context, user uuid.UUID, limit, offset int) ([]domain.Entitlement, error) {
	rows, err := p.query(ctx, `SELECT id,user_id,kind,starts_at,expires_at,revoked_at FROM entitlements WHERE user_id=$1 ORDER BY starts_at DESC,id DESC LIMIT $2 OFFSET $3`, user, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Entitlement{}
	for rows.Next() {
		var entitlement domain.Entitlement
		if err := rows.Scan(&entitlement.ID, &entitlement.UserID, &entitlement.Kind, &entitlement.StartsAt, &entitlement.ExpiresAt, &entitlement.RevokedAt); err != nil {
			return nil, storeErr(err)
		}
		out = append(out, entitlement)
	}
	return out, rows.Err()
}

func (p *Postgres) ListUsageRecords(ctx context.Context, user uuid.UUID, limit, offset int) ([]domain.UsageRecord, error) {
	rows, err := p.pool.Query(ctx, `SELECT id,user_id,session_id,audio_seconds,characters,created_at FROM usage_records WHERE user_id=$1 ORDER BY created_at DESC,id DESC LIMIT $2 OFFSET $3`, user, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.UsageRecord{}
	for rows.Next() {
		var v domain.UsageRecord
		if err := rows.Scan(&v.ID, &v.UserID, &v.SessionID, &v.AudioSeconds, &v.Characters, &v.CreatedAt); err != nil {
			return nil, storeErr(err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (p *Postgres) AccountOverview(ctx context.Context, user uuid.UUID, now time.Time) (domain.AccountOverview, error) {
	accountUser, err := p.UserByID(ctx, user)
	if err != nil {
		return domain.AccountOverview{}, err
	}
	overview := domain.AccountOverview{User: accountUser}
	if err := p.pool.QueryRow(ctx, `SELECT COALESCE(sum(`+meteredSeconds+`),0)::bigint,count(*),max(GREATEST(u.created_at,m.updated_at)) FROM `+meteredSessions+` WHERE s.user_id=$1 AND `+sessionWasUsed, user).Scan(&overview.Usage.AudioSeconds, &overview.Usage.SessionCount, &overview.Usage.LastUsedAt); err != nil {
		return domain.AccountOverview{}, storeErr(err)
	}
	rows, err := p.pool.Query(ctx, `SELECT e.id,e.user_id,e.kind,e.starts_at,e.expires_at,GREATEST(e.starts_at,COALESCE(s.period_starts_at,e.starts_at)) FROM entitlements e LEFT JOIN app_store_subscriptions s ON s.entitlement_id=e.id WHERE e.user_id=$1 AND e.revoked_at IS NULL ORDER BY e.expires_at DESC,e.id DESC`, user)
	if err != nil {
		return domain.AccountOverview{}, storeErr(err)
	}
	defer rows.Close()
	var periods []domain.EntitlementPeriod
	for rows.Next() {
		var value domain.EntitlementPeriod
		if err := rows.Scan(&value.ID, &value.UserID, &value.Kind, &value.StartsAt, &value.ExpiresAt, &value.PeriodStartsAt); err != nil {
			return domain.AccountOverview{}, storeErr(err)
		}
		periods = append(periods, value)
	}
	if err := rows.Err(); err != nil {
		return domain.AccountOverview{}, storeErr(err)
	}
	if current, ok := domain.CurrentEntitlement(periods, now); ok {
		overview.Entitlement, overview.PeriodStartsAt = &current.Entitlement, current.PeriodStartsAt.UTC()
		if overview.PeriodStartsAt.After(now) {
			// Renewed early: the period that is ending is still the current one.
			overview.PeriodStartsAt, _ = domain.QuotaPeriod(overview.PeriodStartsAt, current.ExpiresAt, now)
		}
	}
	return overview, nil
}

func (p *Postgres) ListAccountUsage(ctx context.Context, user uuid.UUID, limit, offset int) ([]domain.AccountUsage, error) {
	rows, err := p.pool.Query(ctx, `SELECT s.id,s.created_at,s.ended_at,`+meteredSeconds+`,COALESCE(s.source_language,''),COALESCE(s.target_language,'') FROM `+meteredSessions+` WHERE s.user_id=$1 ORDER BY s.created_at DESC,s.id DESC LIMIT $2 OFFSET $3`, user, limit, offset)
	if err != nil {
		return nil, storeErr(err)
	}
	defer rows.Close()
	out := []domain.AccountUsage{}
	for rows.Next() {
		var value domain.AccountUsage
		if err := rows.Scan(&value.SessionID, &value.StartedAt, &value.EndedAt, &value.DurationSeconds, &value.SourceLanguage, &value.TargetLanguage); err != nil {
			return nil, storeErr(err)
		}
		out = append(out, value)
	}
	return out, storeErr(rows.Err())
}

// ListUsageStatsSessions reads used sessions for the usage summary, the same
// ones AccountOverview counts.
func (p *Postgres) ListUsageStatsSessions(ctx context.Context, user uuid.UUID, since, until time.Time, limit int) ([]domain.UsageStatsSession, error) {
	rows, err := p.pool.Query(ctx, `SELECT s.created_at,`+meteredSeconds+`,COALESCE(s.source_language,''),COALESCE(s.target_language,'') FROM `+meteredSessions+` WHERE s.user_id=$1 AND s.created_at>=$2 AND s.created_at<$3 AND `+sessionWasUsed+` ORDER BY s.created_at DESC,s.id DESC LIMIT $4`, user, since.UTC(), until.UTC(), limit)
	if err != nil {
		return nil, storeErr(err)
	}
	defer rows.Close()
	out := []domain.UsageStatsSession{}
	for rows.Next() {
		var value domain.UsageStatsSession
		if err := rows.Scan(&value.StartedAt, &value.AudioSeconds, &value.SourceLanguage, &value.TargetLanguage); err != nil {
			return nil, storeErr(err)
		}
		out = append(out, value)
	}
	return out, storeErr(rows.Err())
}

// ListUsageSessions lists used sessions the same way ListUsageStatsSessions
// reads them, so the list adds up to the summary's totals.
func (p *Postgres) ListUsageSessions(ctx context.Context, user uuid.UUID, filter domain.UsageSessionsFilter) ([]domain.UsageSession, error) {
	rows, err := p.pool.Query(ctx, `SELECT s.id,s.created_at,s.ended_at,`+meteredSeconds+`,COALESCE(s.source_language,''),COALESCE(s.target_language,'') FROM `+meteredSessions+` WHERE s.user_id=$1 AND s.created_at>=$2 AND s.created_at<$3 AND `+sessionWasUsed+` AND ($4='' OR (s.source_language=$4 AND s.target_language=$5)) ORDER BY s.created_at DESC,s.id DESC LIMIT $6`, user, filter.Since.UTC(), filter.Until.UTC(), filter.SourceLanguage, filter.TargetLanguage, filter.Limit)
	if err != nil {
		return nil, storeErr(err)
	}
	defer rows.Close()
	out := []domain.UsageSession{}
	for rows.Next() {
		var value domain.UsageSession
		if err := rows.Scan(&value.SessionID, &value.StartedAt, &value.EndedAt, &value.AudioSeconds, &value.SourceLanguage, &value.TargetLanguage); err != nil {
			return nil, storeErr(err)
		}
		out = append(out, value)
	}
	return out, storeErr(rows.Err())
}

func (p *Postgres) AccountIdentity(ctx context.Context, userID uuid.UUID) (domain.AccountIdentity, error) {
	var profile domain.AccountIdentity
	var phone string
	if err := p.pool.QueryRow(ctx, `SELECT COALESCE(username,''),email,COALESCE(phone,''),email_verified_at IS NOT NULL,EXISTS(SELECT 1 FROM apple_identities a WHERE a.user_id=users.id) FROM users WHERE id=$1 AND disabled_at IS NULL`, userID).Scan(&profile.Username, &profile.Email, &phone, &profile.EmailVerified, &profile.AppleLinked); err != nil {
		return domain.AccountIdentity{}, storeErr(err)
	}
	profile.Email = publicEmail(profile.Email)
	if profile.Username == "" {
		profile.Username = domain.LegacyUsername
	}
	if len(phone) == len("+8613800138000") && strings.HasPrefix(phone, "+86") {
		profile.MaskedPhone = phone[:6] + "****" + phone[len(phone)-4:]
	}
	return profile, nil
}

func (p *Postgres) UpdateIdentity(ctx context.Context, input domain.UpdateIdentityParams) (domain.User, error) {
	var user domain.User
	// A password is checked before the transaction opens: that takes a while,
	// and would hold a connection and the user's row.
	verifiedHash := ""
	if input.AppleSubject == "" && input.EmailCode == "" {
		hash, err := p.UserPasswordHash(ctx, input.UserID)
		if err != nil {
			return domain.User{}, err
		}
		if valid, err := auth.VerifyPassword(hash, input.CurrentPassword); err != nil || !valid {
			return domain.User{}, domain.ErrUnauthorized
		}
		verifiedHash = hash
	}
	// refused is returned after the transaction commits, so a wrong code counts
	// as an attempt. Nothing is written to the account before that point.
	var refused error
	err := p.tx(ctx, func(t pgx.Tx) error {
		var hash, username, phone, existingEmail string
		var verified bool
		if err := t.QueryRow(ctx, `SELECT password_hash,COALESCE(username,''),COALESCE(phone,''),email,email_verified_at IS NOT NULL FROM users WHERE id=$1 AND disabled_at IS NULL FOR UPDATE`, input.UserID).Scan(&hash, &username, &phone, &existingEmail, &verified); err != nil {
			return storeErr(err)
		}
		withPassword := false
		switch {
		case input.AppleSubject != "":
			var linked bool
			if err := t.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM apple_identities WHERE subject=$1 AND user_id=$2)`, input.AppleSubject, input.UserID).Scan(&linked); err != nil {
				return storeErr(err)
			}
			if !linked {
				return domain.ErrUnauthorized
			}
		case input.EmailCode != "":
			ok := false
			if verified {
				var err error
				if ok, err = checkEmailCode(ctx, t, existingEmail, input.EmailCode, input.CodePepper, input.Now.UTC()); err != nil {
					return err
				}
			}
			if !ok {
				refused = domain.ErrEmailCodeInvalid
				return nil
			}
		default:
			// The password was changed since it was checked.
			if verifiedHash == "" || hash != verifiedHash {
				return domain.ErrUnauthorized
			}
			withPassword = true
		}
		// A legacy account is one created before both optional identity columns
		// existed. Its first completion can add username and phone but must retain
		// the pre-existing email login identity.
		email := input.Email
		if email == "" || (username == "" && phone == "") {
			email = existingEmail
		}
		// email_verified_at belongs to the address: a new one starts unproven.
		var provenAt *time.Time
		if email != existingEmail {
			switch {
			case input.NewEmailCode != "":
				ok, err := checkEmailCode(ctx, t, email, input.NewEmailCode, input.CodePepper, input.Now.UTC())
				if err != nil {
					return err
				}
				if !ok {
					refused = domain.ErrEmailCodeInvalid
					return nil
				}
				now := input.Now.UTC()
				provenAt = &now
			case !withPassword:
				// Without a password, an unproven address would lock the
				// holder out of email sign-in.
				return domain.ErrEmailNotVerified
			}
		}
		if err := t.QueryRow(ctx, `UPDATE users SET username=$2,email=$3,phone=COALESCE(NULLIF($4,''),phone),email_verified_at=CASE WHEN email=$3 THEN email_verified_at ELSE $5::timestamptz END WHERE id=$1 RETURNING id,username,COALESCE(phone,''),email,role,created_at,auth_version`, input.UserID, input.Username, email, input.Phone, provenAt).Scan(&user.ID, &user.Username, &user.Phone, &user.Email, &user.Role, &user.CreatedAt, &user.AuthVersion); err != nil {
			return storeErr(err)
		}
		if input.EmailCode != "" {
			if err := deleteEmailCode(ctx, t, existingEmail); err != nil {
				return err
			}
		}
		if email != existingEmail && input.NewEmailCode != "" {
			return deleteEmailCode(ctx, t, email)
		}
		return nil
	})
	if err == nil {
		err = refused
	}
	if err != nil {
		return domain.User{}, err
	}
	user.Email = publicEmail(user.Email)
	return user, nil
}

// ListDevices lists the devices that are still signed in: not signed out
// remotely, and holding a refresh token that is neither revoked nor expired.
// A device that logged out itself, or whose tokens lapsed after 30 days
// unused, is no longer a signed-in device and is left out.
func (p *Postgres) ListDevices(ctx context.Context, user uuid.UUID) ([]domain.Device, error) {
	rows, err := p.pool.Query(ctx, `SELECT d.id,d.install_id,COALESCE(d.platform,''),COALESCE(d.model,''),COALESCE(d.app_version,''),COALESCE(d.virtual,''),d.last_seen_at,d.created_at FROM user_devices d
		WHERE d.user_id=$1 AND d.signed_out_at IS NULL
		AND EXISTS(SELECT 1 FROM refresh_tokens r WHERE r.user_id=d.user_id AND r.install_id=d.install_id AND r.revoked_at IS NULL AND r.expires_at>now())
		ORDER BY d.last_seen_at DESC,d.id DESC`, user)
	if err != nil {
		return nil, storeErr(err)
	}
	defer rows.Close()
	out := []domain.Device{}
	for rows.Next() {
		var d domain.Device
		if err := rows.Scan(&d.ID, &d.InstallID, &d.Platform, &d.Model, &d.AppVersion, &d.Virtual, &d.LastSeenAt, &d.CreatedAt); err != nil {
			return nil, storeErr(err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (p *Postgres) ListAuditLogs(ctx context.Context, limit, offset int) ([]domain.AuditLog, error) {
	rows, err := p.pool.Query(ctx, `SELECT id,admin_id,action,target_type,target_id,metadata,created_at FROM audit_logs ORDER BY created_at DESC,id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	logs := []domain.AuditLog{}
	for rows.Next() {
		var value domain.AuditLog
		if err := rows.Scan(&value.ID, &value.AdminID, &value.Action, &value.TargetType, &value.TargetID, &value.Metadata, &value.CreatedAt); err != nil {
			return nil, storeErr(err)
		}
		logs = append(logs, value)
	}
	return logs, rows.Err()
}
