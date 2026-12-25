package store

import (
	"context"
	"errors"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Columns of a recording that is not tombstoned.
const recordingColumns = `id,user_id,session_id,recording_id,key_version,byte_size,duration_ms,content_type,started_at,created_at,content_mac`

func scanRecording(row pgx.Row) (domain.Recording, error) {
	var r domain.Recording
	err := row.Scan(&r.ID, &r.UserID, &r.SessionID, &r.RecordingID, &r.KeyVersion, &r.SizeBytes, &r.DurationMS, &r.ContentType, &r.StartedAt, &r.CreatedAt, &r.ContentMAC)
	return r, storeErr(err)
}

// recordingTargetOpen rejects uploads into a disabled or deleted account, a
// session deleted by its owner, and another user's session. A session the
// server has never seen is accepted: it may have no completed turn.
func recordingTargetOpen(ctx context.Context, t pgx.Tx, user, session uuid.UUID) error {
	if err := accountOpen(ctx, t, user); err != nil {
		return err
	}
	var owner uuid.UUID
	var deletedAt *time.Time
	err := storeErr(t.QueryRow(ctx, `SELECT user_id,deleted_at FROM history_sessions WHERE id=$1`, session).Scan(&owner, &deletedAt))
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return nil
	case err != nil:
		return err
	case owner != user:
		return domain.ErrNotFound
	case deletedAt != nil:
		return domain.ErrConflict
	}
	return nil
}

// storedRecording finds the stored recording of one client id. ErrConflict
// means it was deleted, ErrNotFound that it was never stored.
func storedRecording(ctx context.Context, t pgx.Tx, user, session, recording uuid.UUID) (domain.Recording, error) {
	var id uuid.UUID
	var deletedAt *time.Time
	if err := t.QueryRow(ctx, `SELECT id,deleted_at FROM history_recordings WHERE user_id=$1 AND session_id=$2 AND recording_id=$3 AND stored_at IS NOT NULL`, user, session, recording).Scan(&id, &deletedAt); err != nil {
		return domain.Recording{}, storeErr(err)
	}
	if deletedAt != nil {
		return domain.Recording{}, domain.ErrConflict
	}
	return scanRecording(t.QueryRow(ctx, `SELECT `+recordingColumns+` FROM history_recordings WHERE id=$1`, id))
}

func (p *Postgres) BeginRecording(ctx context.Context, x domain.Recording, userMaxBytes int64) (domain.Recording, bool, error) {
	if x.ID == uuid.Nil || x.UserID == uuid.Nil || x.SessionID == uuid.Nil || x.RecordingID == uuid.Nil || x.KeyVersion < 1 || x.SizeBytes < 1 || x.DurationMS < 1 || x.StartedAt.IsZero() || x.CreatedAt.IsZero() {
		return domain.Recording{}, false, domain.ErrInvalid
	}
	var out domain.Recording
	var begun bool
	err := p.tx(ctx, func(t pgx.Tx) error {
		if err := lockHistoryUser(ctx, t, x.UserID); err != nil {
			return err
		}
		if err := recordingTargetOpen(ctx, t, x.UserID, x.SessionID); err != nil {
			return err
		}
		existing, err := storedRecording(ctx, t, x.UserID, x.SessionID, x.RecordingID)
		if err == nil {
			out = existing
			return nil
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		var count, bytes int64
		if err := t.QueryRow(ctx, `SELECT count(*),COALESCE(sum(byte_size),0)::bigint FROM history_recordings WHERE user_id=$1 AND deleted_at IS NULL`, x.UserID).Scan(&count, &bytes); err != nil {
			return storeErr(err)
		}
		if count >= domain.RecordingMaxLive || x.SizeBytes > userMaxBytes-bytes {
			return domain.ErrRecordingLimitExceeded
		}
		out, err = scanRecording(t.QueryRow(ctx, `INSERT INTO history_recordings(id,user_id,session_id,recording_id,key_version,byte_size,duration_ms,content_type,started_at,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING `+recordingColumns, x.ID, x.UserID, x.SessionID, x.RecordingID, x.KeyVersion, x.SizeBytes, x.DurationMS, x.ContentType, x.StartedAt.UTC(), x.CreatedAt.UTC()))
		begun = err == nil
		return err
	})
	return out, begun, err
}

func (p *Postgres) CompleteRecording(ctx context.Context, user, id uuid.UUID, contentMAC []byte, now time.Time) (domain.Recording, bool, error) {
	if user == uuid.Nil || id == uuid.Nil || len(contentMAC) != 32 || now.IsZero() {
		return domain.Recording{}, false, domain.ErrInvalid
	}
	var out domain.Recording
	var stored bool
	err := p.tx(ctx, func(t pgx.Tx) error {
		if err := lockHistoryUser(ctx, t, user); err != nil {
			return err
		}
		upload, err := scanRecording(t.QueryRow(ctx, `SELECT `+recordingColumns+` FROM history_recordings WHERE id=$1 AND user_id=$2 AND stored_at IS NULL FOR UPDATE`, id, user))
		if err != nil {
			return err
		}
		// The session or account may have been deleted while audio streamed in.
		if err := recordingTargetOpen(ctx, t, user, upload.SessionID); err != nil {
			return err
		}
		existing, err := storedRecording(ctx, t, user, upload.SessionID, upload.RecordingID)
		if err == nil {
			out = existing
			return nil
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		out, err = scanRecording(t.QueryRow(ctx, `UPDATE history_recordings SET content_mac=$2,stored_at=$3 WHERE id=$1 RETURNING `+recordingColumns, id, contentMAC, now.UTC()))
		stored = err == nil
		return err
	})
	return out, stored, err
}

func (p *Postgres) ListRecordings(ctx context.Context, user, session uuid.UUID) ([]domain.Recording, error) {
	if user == uuid.Nil || session == uuid.Nil {
		return nil, domain.ErrInvalid
	}
	rows, err := p.pool.Query(ctx, `SELECT `+recordingColumns+` FROM history_recordings WHERE user_id=$1 AND session_id=$2 AND stored_at IS NOT NULL AND deleted_at IS NULL ORDER BY started_at,id`, user, session)
	if err != nil {
		return nil, storeErr(err)
	}
	defer rows.Close()
	out := []domain.Recording{}
	for rows.Next() {
		value, err := scanRecording(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, storeErr(rows.Err())
}

func (p *Postgres) RecordingByClientID(ctx context.Context, user, session, recording uuid.UUID) (domain.Recording, error) {
	if user == uuid.Nil || session == uuid.Nil || recording == uuid.Nil {
		return domain.Recording{}, domain.ErrInvalid
	}
	return scanRecording(p.pool.QueryRow(ctx, `SELECT `+recordingColumns+` FROM history_recordings WHERE user_id=$1 AND session_id=$2 AND recording_id=$3 AND stored_at IS NOT NULL AND deleted_at IS NULL`, user, session, recording))
}

func (p *Postgres) DeleteRecording(ctx context.Context, user, session, recording uuid.UUID, now time.Time) error {
	if user == uuid.Nil || session == uuid.Nil || recording == uuid.Nil || now.IsZero() {
		return domain.ErrInvalid
	}
	return p.tx(ctx, func(t pgx.Tx) error {
		if err := lockHistoryUser(ctx, t, user); err != nil {
			return err
		}
		stored, err := storedRecording(ctx, t, user, session, recording)
		if errors.Is(err, domain.ErrConflict) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = t.Exec(ctx, tombstoneRecordings+` AND id=$3`, user, now.UTC(), stored.ID)
		return storeErr(err)
	})
}

// tombstoneRecordings deletes a user's stored recordings; callers may narrow it
// from $3 on. Uploads in progress are left alone: CompleteRecording refuses
// them once their session or account is deleted.
const tombstoneRecordings = `UPDATE history_recordings SET duration_ms=NULL,started_at=NULL,content_mac=NULL,deleted_at=GREATEST($2::timestamptz,created_at) WHERE user_id=$1 AND stored_at IS NOT NULL AND deleted_at IS NULL`

func tombstoneSessionRecordings(ctx context.Context, t pgx.Tx, user, session uuid.UUID, now time.Time) error {
	_, err := t.Exec(ctx, tombstoneRecordings+` AND session_id=$3`, user, now, session)
	return storeErr(err)
}

func (p *Postgres) RemovableRecordings(ctx context.Context, abandonedBefore time.Time, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	if abandonedBefore.IsZero() || limit < 1 || limit > 1000 {
		return nil, domain.ErrInvalid
	}
	rows, err := p.pool.Query(ctx, `SELECT id FROM history_recordings WHERE file_removed_at IS NULL AND (deleted_at IS NOT NULL OR stored_at IS NULL) AND (stored_at IS NOT NULL OR created_at<$1) AND id>$2 ORDER BY id LIMIT $3`, abandonedBefore.UTC(), after, limit)
	if err != nil {
		return nil, storeErr(err)
	}
	defer rows.Close()
	out := []uuid.UUID{}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, storeErr(err)
		}
		out = append(out, id)
	}
	return out, storeErr(rows.Err())
}

// RecordingFileRemoved drops the row of an upload that was never stored and
// marks a tombstone as finished.
func (p *Postgres) RecordingFileRemoved(ctx context.Context, id uuid.UUID, now time.Time) error {
	if id == uuid.Nil || now.IsZero() {
		return domain.ErrInvalid
	}
	return p.tx(ctx, func(t pgx.Tx) error {
		if _, err := t.Exec(ctx, `DELETE FROM history_recordings WHERE id=$1 AND stored_at IS NULL`, id); err != nil {
			return storeErr(err)
		}
		_, err := t.Exec(ctx, `UPDATE history_recordings SET file_removed_at=$2 WHERE id=$1 AND deleted_at IS NOT NULL AND file_removed_at IS NULL`, id, now.UTC())
		return storeErr(err)
	})
}
