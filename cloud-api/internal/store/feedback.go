package store

import (
	"context"
	"errors"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (p *Postgres) CreateFeedbackMessage(ctx context.Context, x domain.FeedbackMessage) error {
	if err := x.Normalize(); err != nil || x.CreatedAt.IsZero() {
		return domain.ErrInvalid
	}
	now := x.CreatedAt.UTC()
	return p.tx(ctx, func(t pgx.Tx) error {
		// Serialized per user, so parallel requests cannot pass the limit and
		// nothing is filed while the account is being deleted.
		if err := lockUserSessionArbitration(ctx, t, x.UserID); err != nil {
			return err
		}
		if err := accountOpen(ctx, t, x.UserID); err != nil {
			return err
		}
		var owner uuid.UUID
		err := t.QueryRow(ctx, `SELECT user_id FROM feedback_messages WHERE id=$1`, x.ID).Scan(&owner)
		switch {
		case err == nil && owner == x.UserID:
			return nil
		case err == nil:
			return domain.ErrConflict
		case !errors.Is(err, pgx.ErrNoRows):
			return storeErr(err)
		}
		// The oldest message that still counts decides when the next may come.
		var oldest time.Time
		err = t.QueryRow(ctx, `SELECT created_at FROM feedback_messages WHERE user_id=$1 AND created_at>$2 ORDER BY created_at DESC OFFSET $3 LIMIT 1`, x.UserID, now.Add(-24*time.Hour), domain.FeedbackPerDay-1).Scan(&oldest)
		if err == nil {
			return domain.RateLimitedError{RetryAfterSeconds: max(1, int(oldest.Add(24*time.Hour).Sub(now).Seconds()))}
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return storeErr(err)
		}
		_, err = t.Exec(ctx, `INSERT INTO feedback_messages(id,user_id,message,diagnostics,platform,app_version,created_at) VALUES($1,$2,$3,NULLIF($4,''),NULLIF($5,''),NULLIF($6,''),$7)`,
			x.ID, x.UserID, x.Message, x.Diagnostics, x.Platform, x.AppVersion, now)
		return storeErr(err)
	})
}

// PruneFeedbackMessages deletes messages created before cutoff, at most limit.
func (p *Postgres) PruneFeedbackMessages(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if cutoff.IsZero() || limit < 1 {
		return 0, domain.ErrInvalid
	}
	tag, err := p.pool.Exec(ctx, `DELETE FROM feedback_messages WHERE id IN (SELECT id FROM feedback_messages WHERE created_at<$1 ORDER BY created_at LIMIT $2 FOR UPDATE SKIP LOCKED)`, cutoff.UTC(), limit)
	return tag.RowsAffected(), storeErr(err)
}

func (p *Postgres) ListFeedbackMessages(ctx context.Context, limit, offset int) ([]domain.FeedbackMessage, error) {
	rows, err := p.pool.Query(ctx, `SELECT f.id,f.user_id,COALESCE(u.username,''),f.message,COALESCE(f.diagnostics,''),COALESCE(f.platform,''),COALESCE(f.app_version,''),f.created_at FROM feedback_messages f JOIN users u ON u.id=f.user_id ORDER BY f.created_at DESC,f.id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, storeErr(err)
	}
	defer rows.Close()
	out := []domain.FeedbackMessage{}
	for rows.Next() {
		var x domain.FeedbackMessage
		if err := rows.Scan(&x.ID, &x.UserID, &x.Username, &x.Message, &x.Diagnostics, &x.Platform, &x.AppVersion, &x.CreatedAt); err != nil {
			return nil, storeErr(err)
		}
		out = append(out, x)
	}
	return out, storeErr(rows.Err())
}

// AccountStorage counts exactly what the history and recording limits count.
func (p *Postgres) AccountStorage(ctx context.Context, user uuid.UUID) (domain.AccountStorage, error) {
	var x domain.AccountStorage
	err := p.pool.QueryRow(ctx, `SELECT
(SELECT count(*) FROM history_sessions WHERE user_id=$1 AND deleted_at IS NULL),
(SELECT count(*) FROM history_turns WHERE user_id=$1 AND deleted_at IS NULL),
r.count,r.bytes FROM (SELECT count(*) AS count,COALESCE(sum(byte_size),0)::bigint AS bytes FROM history_recordings WHERE user_id=$1 AND deleted_at IS NULL) r`, user).
		Scan(&x.HistorySessions, &x.HistoryTurns, &x.Recordings, &x.RecordingBytes)
	return x, storeErr(err)
}
