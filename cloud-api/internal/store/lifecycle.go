package store

import (
	"context"
	"errors"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (p *Postgres) CreateAuthorizedTranslationSession(ctx context.Context, s domain.TranslationSession, now time.Time) error {
	return p.CreateSession(ctx, s, now)
}

// CreateAuthorizedTranslationSessionWithLimit enforces the per-user concurrent
// active-session governance in the same transaction as the creation: the oldest
// active sessions are ended with the device-replacement reason so the new
// creation succeeds within maxConcurrent.
func (p *Postgres) CreateAuthorizedTranslationSessionWithLimit(ctx context.Context, s domain.TranslationSession, now time.Time, limit int) error {
	if limit < 1 {
		return domain.ErrInvalid
	}
	return p.createSessionWithLimit(ctx, s, now, limit)
}
func (p *Postgres) EndTranslationSession(ctx context.Context, user, id uuid.UUID, now time.Time) error {
	return p.setSessionTerminal(ctx, user, id, "ended_at", domain.TerminationEnded, now)
}
func (p *Postgres) RevokeTranslationSession(ctx context.Context, user, id uuid.UUID, now time.Time) error {
	return p.setSessionTerminal(ctx, user, id, "revoked_at", domain.TerminationRevoked, now)
}
func (p *Postgres) setSessionTerminal(ctx context.Context, user, id uuid.UUID, column string, reason domain.TranslationTerminationReason, now time.Time) error {
	if column != "ended_at" && column != "revoked_at" {
		return domain.ErrInvalid
	}
	// COALESCE keeps both the first terminal timestamp and the first recorded
	// reason, so repeated or crossed terminal calls stay idempotent and never
	// rewrite why a session originally stopped being usable.
	tag, err := p.pool.Exec(ctx, "UPDATE translation_sessions SET "+column+"=COALESCE("+column+",GREATEST($3::timestamptz,created_at)), termination_reason=COALESCE(termination_reason,$4) WHERE id=$1 AND user_id=$2", id, user, now.UTC(), string(reason))
	if err != nil {
		return storeErr(err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// TranslationSessionState is the persisted source of truth for one presented
// translation token identity set. It returns domain.ErrUnauthorized when the
// identifiers match no session. Otherwise it reports the persisted
// owner/session/JTI/install data together with Active and the resolved
// TerminationReason: a stored reason wins; sessions that are still stored as
// active but unusable get the read-time reason for user disablement,
// entitlement revocation, or natural expiry.
func (p *Postgres) TranslationSessionState(ctx context.Context, user, session, entitlement, jti uuid.UUID, now time.Time) (domain.TranslationSessionAuthorization, error) {
	state := domain.TranslationSessionAuthorization{}
	evaluationAt := now.UTC()
	var userEnabled, entitlementActive bool
	err := p.pool.QueryRow(ctx, `SELECT s.user_id,s.id,s.entitlement_id,s.jti,s.install_id,s.expires_at,s.ended_at,s.revoked_at,COALESCE(s.termination_reason,''),u.disabled_at IS NULL,(e.revoked_at IS NULL AND e.starts_at<=$5 AND e.expires_at>$5)
FROM translation_sessions s
JOIN users u ON u.id=s.user_id
JOIN entitlements e ON e.id=s.entitlement_id AND e.user_id=s.user_id
WHERE s.id=$1 AND s.user_id=$2 AND s.entitlement_id=$3 AND s.jti=$4`, session, user, entitlement, jti, evaluationAt).
		Scan(&state.UserID, &state.SessionID, &state.EntitlementID, &state.JTI, &state.InstallID, &state.ExpiresAt, &state.EndedAt, &state.RevokedAt, &state.TerminationReason, &userEnabled, &entitlementActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.TranslationSessionAuthorization{}, domain.ErrUnauthorized
	}
	if err != nil {
		return domain.TranslationSessionAuthorization{}, storeErr(err)
	}
	state.Active = userEnabled && entitlementActive && state.EndedAt == nil && state.RevokedAt == nil && state.ExpiresAt.After(evaluationAt)
	if !state.Active && state.TerminationReason == "" {
		switch {
		case !userEnabled:
			state.TerminationReason = domain.TerminationUserDisabled
		case !entitlementActive:
			state.TerminationReason = domain.TerminationEntitlementRevoked
		case !state.ExpiresAt.After(evaluationAt):
			state.TerminationReason = domain.TerminationExpired
		}
	}
	return state, nil
}

func (p *Postgres) ExtendTranslationSession(ctx context.Context, user, session, jti uuid.UUID, until, now time.Time) error {
	_, err := p.pool.Exec(ctx, `UPDATE translation_sessions s SET expires_at=LEAST($4::timestamptz,e.expires_at)
FROM entitlements e
WHERE s.id=$1 AND s.user_id=$2 AND s.jti=$3 AND s.ended_at IS NULL AND s.revoked_at IS NULL AND s.expires_at>$5
AND e.id=s.entitlement_id AND e.user_id=s.user_id AND e.revoked_at IS NULL AND LEAST($4::timestamptz,e.expires_at)>s.expires_at`, session, user, jti, until.UTC(), now.UTC())
	return storeErr(err)
}

func (p *Postgres) StackAnnualEntitlement(ctx context.Context, user uuid.UUID, now time.Time) (domain.Entitlement, error) {
	var e domain.Entitlement
	err := p.tx(ctx, func(t pgx.Tx) error {
		if _, err := t.Exec(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, user); err != nil {
			return err
		}
		return t.QueryRow(ctx, `WITH start AS (SELECT GREATEST($2::timestamptz,COALESCE((SELECT max(expires_at) FROM entitlements WHERE user_id=$1 AND revoked_at IS NULL),$2::timestamptz)) AS at) INSERT INTO entitlements(user_id,kind,starts_at,expires_at) SELECT $1,'package',at,at+interval '365 days' FROM start RETURNING id,user_id,kind,starts_at,expires_at`, user, now.UTC()).Scan(&e.ID, &e.UserID, &e.Kind, &e.StartsAt, &e.ExpiresAt)
	})
	return e, storeErr(err)
}
func (p *Postgres) RevokeEntitlement(ctx context.Context, user, id uuid.UUID, now time.Time) error {
	return p.tx(ctx, func(t pgx.Tx) error {
		// Revocation shares the per-user arbitration lock with session creation
		// (same lock, taken first) so a concurrent creation can never slip past
		// the entitlement re-check and return a grant that is already revoked.
		if err := lockUserSessionArbitration(ctx, t, user); err != nil {
			return err
		}
		tag, err := t.Exec(ctx, `UPDATE entitlements SET revoked_at=COALESCE(revoked_at,GREATEST($3::timestamptz,created_at)) WHERE id=$1 AND user_id=$2`, id, user, now.UTC())
		if err != nil {
			return storeErr(err)
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrNotFound
		}
		// Revoking the entitlement terminates its sessions in the same
		// transaction so the terminal reason is recorded consistently.
		_, err = t.Exec(ctx, `UPDATE translation_sessions SET revoked_at=COALESCE(revoked_at,GREATEST($4::timestamptz,created_at)), termination_reason=COALESCE(termination_reason,$5) WHERE user_id=$1 AND entitlement_id=$2 AND expires_at>$3 AND ended_at IS NULL AND revoked_at IS NULL`, user, id, now.UTC(), now.UTC(), string(domain.TerminationEntitlementRevoked))
		return storeErr(err)
	})
}
func (p *Postgres) DisableUser(ctx context.Context, admin, user uuid.UUID, now time.Time) error {
	return p.tx(ctx, func(t pgx.Tx) error {
		// Disablement shares the per-user arbitration lock with session
		// creation (same lock, taken first), so the terminal scan below always
		// observes every session a concurrent creation could insert: either
		// the creation commits first and this scan terminates it with the
		// user-disabled reason, or it runs after this commit and its insert
		// re-check rejects the disabled owner.
		if err := lockUserSessionArbitration(ctx, t, user); err != nil {
			return err
		}
		tag, err := t.Exec(ctx, `UPDATE users SET disabled_at=$2 WHERE id=$1 AND role<>'admin' AND disabled_at IS NULL`, user, now.UTC())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrNotFound
		}
		// Disabling the user terminates its active sessions in the same
		// transaction, so a still-present translation token stops authorizing
		// immediately and records why.
		_, err = t.Exec(ctx, `UPDATE translation_sessions SET revoked_at=COALESCE(revoked_at,GREATEST($2::timestamptz,created_at)), termination_reason=COALESCE(termination_reason,$3) WHERE user_id=$1 AND expires_at>$2 AND ended_at IS NULL AND revoked_at IS NULL`, user, now.UTC(), string(domain.TerminationUserDisabled))
		if err != nil {
			return err
		}
		_, err = t.Exec(ctx, `INSERT INTO audit_logs(admin_id,action,target_type,target_id,metadata) VALUES($1,'user.disable','user',$2,'{}')`, admin, user)
		return err
	})
}
func (p *Postgres) ListCodeBatches(ctx context.Context, limit, offset int) ([]domain.CodeBatch, error) {
	rows, err := p.query(ctx, `SELECT cb.id,cb.name,cb.duration_days,cb.created_by,cb.created_at,cb.disabled_at,count(rc.id)::int,count(rc.redeemed_at)::int,count(rc.id) FILTER (WHERE rc.redeemed_at IS NULL)::int FROM code_batches cb LEFT JOIN redemption_codes rc ON rc.batch_id=cb.id GROUP BY cb.id ORDER BY cb.created_at DESC,cb.id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.CodeBatch{}
	for rows.Next() {
		var batch domain.CodeBatch
		if err := rows.Scan(&batch.ID, &batch.Name, &batch.DurationDays, &batch.CreatedBy, &batch.CreatedAt, &batch.DisabledAt, &batch.TotalCodes, &batch.RedeemedCodes, &batch.UnredeemedCodes); err != nil {
			return nil, storeErr(err)
		}
		out = append(out, batch)
	}
	return out, rows.Err()
}

func (p *Postgres) DisableCodeBatch(ctx context.Context, admin, batchID uuid.UUID, now time.Time) error {
	return p.tx(ctx, func(t pgx.Tx) error {
		tag, err := t.Exec(ctx, `UPDATE code_batches SET disabled_at=$2 WHERE id=$1 AND disabled_at IS NULL`, batchID, now.UTC())
		if err != nil {
			return storeErr(err)
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrNotFound
		}
		_, err = t.Exec(ctx, `INSERT INTO audit_logs(admin_id,action,target_type,target_id,metadata) VALUES($1,'code_batch.disable','code_batch',$2,'{}'::jsonb)`, admin, batchID)
		return storeErr(err)
	})
}

func (p *Postgres) CreateCodeBatch(ctx context.Context, x domain.CreateBatchParams) (domain.CodeBatch, error) {
	var b domain.CodeBatch
	err := p.tx(ctx, func(t pgx.Tx) error {
		err := t.QueryRow(ctx, `INSERT INTO code_batches(name,duration_days,created_by,created_by_role,created_at) VALUES($1,$2,$3,'admin',$4) RETURNING id,name,duration_days,created_by,created_at`, x.Name, x.DurationDays, x.AdminID, x.Now.UTC()).Scan(&b.ID, &b.Name, &b.DurationDays, &b.CreatedBy, &b.CreatedAt)
		if err != nil {
			return storeErr(err)
		}
		for _, h := range x.CodeHashes {
			if _, err = t.Exec(ctx, `INSERT INTO redemption_codes(batch_id,code_hash) VALUES($1,$2)`, b.ID, h); err != nil {
				return storeErr(err)
			}
		}
		_, err = t.Exec(ctx, `INSERT INTO audit_logs(admin_id,action,target_type,target_id,metadata) VALUES($1,'code_batch.create','code_batch',$2,jsonb_build_object('count',$3::int))`, x.AdminID, b.ID, len(x.CodeHashes))
		return err
	})
	return b, err
}
