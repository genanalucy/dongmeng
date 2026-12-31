package store

import (
	"context"
	"errors"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (p *Postgres) QuotaEntitlement(ctx context.Context, user uuid.UUID, now time.Time) (domain.QuotaEntitlement, error) {
	var value domain.QuotaEntitlement
	err := p.pool.QueryRow(ctx, `SELECT COALESCE(`+currentPlanSQL+`,e.kind),GREATEST(e.starts_at,COALESCE(a.period_starts_at,e.starts_at)),e.expires_at
FROM entitlements e LEFT JOIN app_store_subscriptions a ON a.entitlement_id=e.id
WHERE e.user_id=$1 AND e.revoked_at IS NULL AND e.starts_at<=$2 AND e.expires_at>$2
ORDER BY CASE COALESCE(`+currentPlanSQL+`,e.kind) WHEN 'max' THEN 0 WHEN 'pro' THEN 1 WHEN 'package' THEN 2 ELSE 3 END,e.expires_at DESC,e.id DESC LIMIT 1`, user, now.UTC()).
		Scan(&value.Plan, &value.StartsAt, &value.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.QuotaEntitlement{}, domain.ErrNoEntitlement
	}
	return value, storeErr(err)
}

// meteredSessions is where the statistics and the allowance both read usage,
// so the two always agree. It prefers what the Agent measured; a session it
// never reported on (an older Agent, or an outage) counts what the client
// reported. A session with neither was never used.
const (
	meteredSessions = `translation_sessions s
LEFT JOIN usage_records u ON u.session_id=s.id
LEFT JOIN LATERAL (SELECT sum(audio_seconds) AS seconds,max(updated_at) AS updated_at FROM translation_session_audio WHERE session_id=s.id) m ON true`
	meteredSeconds = `COALESCE(m.seconds,u.audio_seconds,0)::bigint`
	sessionWasUsed = `(m.seconds IS NOT NULL OR u.session_id IS NOT NULL)`
)

func (p *Postgres) SpeechSeconds(ctx context.Context, user uuid.UUID, since, until time.Time) (int64, error) {
	var seconds int64
	err := p.pool.QueryRow(ctx, `SELECT COALESCE(sum(`+meteredSeconds+`),0)::bigint FROM `+meteredSessions+`
WHERE s.user_id=$1 AND s.created_at>=$2 AND s.created_at<$3`, user, since.UTC(), until.UTC()).Scan(&seconds)
	return seconds, storeErr(err)
}

func (p *Postgres) RecordSessionAudio(ctx context.Context, user, session, jti, connection uuid.UUID, seconds int, now time.Time) error {
	tag, err := p.pool.Exec(ctx, `INSERT INTO translation_session_audio(session_id,connection_id,audio_seconds,updated_at)
SELECT s.id,$4,$5,$6 FROM translation_sessions s WHERE s.id=$1 AND s.user_id=$2 AND s.jti=$3
ON CONFLICT (session_id,connection_id) DO UPDATE
SET audio_seconds=GREATEST(translation_session_audio.audio_seconds,EXCLUDED.audio_seconds),updated_at=EXCLUDED.updated_at`, session, user, jti, connection, seconds, now.UTC())
	if err != nil {
		return storeErr(err)
	}
	if tag.RowsAffected() != 1 {
		return domain.ErrUnauthorized
	}
	return nil
}
