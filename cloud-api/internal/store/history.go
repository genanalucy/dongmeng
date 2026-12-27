package store

import (
	"context"
	"errors"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// scanHistorySession reads a history session row. Tombstone timestamps are
// metadata, never secret material.
func scanHistorySession(row pgx.Row) (domain.HistorySession, error) {
	var s domain.HistorySession
	err := row.Scan(&s.ID, &s.UserID, &s.TitleKeyVersion, &s.TitleNonce, &s.TitleCiphertext, &s.TitleUpdatedAt, &s.ProjectID, &s.CreatedAt, &s.DeletedAt)
	return s, storeErr(err)
}

// scanHistoryTurn reads one encrypted turn row. Ciphertext and nonce are
// handled as opaque bytes and must never be logged.
func scanHistoryTurn(row pgx.Row) (domain.EncryptedTurn, error) {
	var t domain.EncryptedTurn
	err := row.Scan(&t.ID, &t.UserID, &t.SessionID, &t.KeyVersion, &t.Nonce, &t.Ciphertext, &t.CreatedAt, &t.DeletedAt)
	return t, storeErr(err)
}

const historySessionColumns = `id,user_id,title_key_version,title_nonce,title_ciphertext,title_updated_at,project_id,created_at,deleted_at`
const historyProjectColumns = `id,user_id,key_version,nonce,ciphertext,created_at,updated_at,deleted_at`

func scanHistoryProject(row pgx.Row) (domain.HistoryProject, error) {
	var value domain.HistoryProject
	err := row.Scan(&value.ID, &value.UserID, &value.KeyVersion, &value.Nonce, &value.Ciphertext, &value.CreatedAt, &value.UpdatedAt, &value.DeletedAt)
	return value, storeErr(err)
}

// validHistoryOperation checks the per-kind shape before any database work.
func validHistoryOperation(x domain.HistoryOperationParams) bool {
	if x.OperationID == uuid.Nil || x.UserID == uuid.Nil || x.Now.IsZero() {
		return false
	}
	hasProject := x.ProjectID != nil && *x.ProjectID != uuid.Nil
	switch x.Kind {
	case domain.HistoryTurnUpsert:
		return x.SessionID != uuid.Nil && x.TurnID != nil && *x.TurnID != uuid.Nil && x.KeyVersion >= 1 && domain.ValidateHistoryCiphertext(x.Nonce, x.Ciphertext) == nil
	case domain.HistorySessionDelete:
		return x.SessionID != uuid.Nil
	case domain.HistoryTitlePatch:
		return x.SessionID != uuid.Nil && x.KeyVersion >= 1 && domain.ValidateHistoryCiphertext(x.TitleNonce, x.TitleCiphertext) == nil
	case domain.HistoryProjectUpsert:
		return x.SessionID == uuid.Nil && hasProject && x.KeyVersion >= 1 && domain.ValidateHistoryCiphertext(x.Nonce, x.Ciphertext) == nil
	case domain.HistoryProjectDelete:
		return x.SessionID == uuid.Nil && hasProject
	case domain.HistorySessionMove:
		return x.SessionID != uuid.Nil && (x.ProjectID == nil || hasProject)
	}
	return false
}
const historyTurnColumns = `id,user_id,session_id,key_version,nonce,ciphertext,created_at,deleted_at`

// lockHistoryUser serializes history writes per user so cap checks and
// tombstones observe a consistent snapshot without a global lock.
func lockHistoryUser(ctx context.Context, t pgx.Tx, user uuid.UUID) error {
	_, err := t.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`, user)
	return storeErr(err)
}

// accountOpen refuses writes into a disabled or deleted account. Callers hold
// the per-user lock, so a deletion is either already visible or comes later
// and clears what they write.
func accountOpen(ctx context.Context, t pgx.Tx, user uuid.UUID) error {
	var enabled bool
	if err := t.QueryRow(ctx, `SELECT disabled_at IS NULL FROM users WHERE id=$1`, user).Scan(&enabled); err != nil {
		return storeErr(err)
	}
	if !enabled {
		return domain.ErrUnauthorized
	}
	return nil
}

// CreateHistorySession persists an owner-scoped history session. Retrying the
// same UUID is idempotent while the session is live; a tombstoned session ID
// can never be resurrected, and foreign IDs are reported as missing.
func (p *Postgres) CreateHistorySession(ctx context.Context, x domain.CreateHistorySessionParams) (domain.HistorySession, error) {
	if err := x.Validate(); err != nil {
		return domain.HistorySession{}, err
	}
	var session domain.HistorySession
	err := p.tx(ctx, func(t pgx.Tx) error {
		if err := lockHistoryUser(ctx, t, x.UserID); err != nil {
			return err
		}
		existing, err := scanHistorySession(t.QueryRow(ctx, `SELECT `+historySessionColumns+` FROM history_sessions WHERE id=$1`, x.ID))
		switch {
		case err == nil:
			switch {
			case existing.UserID != x.UserID:
				return domain.ErrNotFound
			case existing.DeletedAt != nil:
				// Tombstone wins: deleted sessions cannot be re-created.
				return domain.ErrConflict
			default:
				session = existing
				return nil
			}
		case !errors.Is(err, domain.ErrNotFound):
			return err
		}
		var live int
		if err := t.QueryRow(ctx, `SELECT count(*) FROM history_sessions WHERE user_id=$1 AND deleted_at IS NULL`, x.UserID).Scan(&live); err != nil {
			return storeErr(err)
		}
		if live >= domain.HistoryMaxLiveSessions {
			return domain.ErrHistoryLimitExceeded
		}
		created, err := scanHistorySession(t.QueryRow(ctx, `INSERT INTO history_sessions(id,user_id,created_at) VALUES($1,$2,$3) RETURNING `+historySessionColumns, x.ID, x.UserID, x.Now.UTC()))
		session = created
		return err
	})
	return session, err
}

// AppendHistoryTurn stores one completed, already-encrypted turn inside an
// owner-scoped live session. Retrying the same turn UUID is idempotent while
// the turn is live and in the same session; tombstoned turns or sessions
// always reject the append.
func (p *Postgres) AppendHistoryTurn(ctx context.Context, x domain.AppendHistoryTurnParams) (domain.EncryptedTurn, error) {
	if err := x.Validate(); err != nil {
		return domain.EncryptedTurn{}, err
	}
	var turn domain.EncryptedTurn
	err := p.tx(ctx, func(t pgx.Tx) error {
		if err := lockHistoryUser(ctx, t, x.UserID); err != nil {
			return err
		}
		existing, err := scanHistoryTurn(t.QueryRow(ctx, `SELECT `+historyTurnColumns+` FROM history_turns WHERE id=$1`, x.ID))
		switch {
		case err == nil:
			switch {
			case existing.UserID != x.UserID:
				return domain.ErrNotFound
			case existing.DeletedAt != nil:
				// Tombstone wins: cleared turns cannot be rewritten.
				return domain.ErrConflict
			case existing.SessionID != x.SessionID:
				return domain.ErrConflict
			default:
				turn = existing
				return nil
			}
		case !errors.Is(err, domain.ErrNotFound):
			return err
		}
		if _, err := scanHistorySession(t.QueryRow(ctx, `SELECT `+historySessionColumns+` FROM history_sessions WHERE id=$1 AND user_id=$2 AND deleted_at IS NULL`, x.SessionID, x.UserID)); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.ErrNotFound
			}
			return err
		}
		var live int
		if err := t.QueryRow(ctx, `SELECT count(*) FROM history_turns WHERE user_id=$1 AND deleted_at IS NULL`, x.UserID).Scan(&live); err != nil {
			return storeErr(err)
		}
		if live >= domain.HistoryMaxLiveTurns {
			return domain.ErrHistoryLimitExceeded
		}
		created, err := scanHistoryTurn(t.QueryRow(ctx, `INSERT INTO history_turns(id,user_id,session_id,key_version,nonce,ciphertext,created_at) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING `+historyTurnColumns, x.ID, x.UserID, x.SessionID, x.KeyVersion, x.Nonce, x.Ciphertext, x.Now.UTC()))
		turn = created
		return err
	})
	return turn, err
}

// HistorySessionByID returns one owned, live history session. Tombstoned and
// foreign sessions are reported as missing.
func (p *Postgres) HistorySessionByID(ctx context.Context, user, id uuid.UUID) (domain.HistorySession, error) {
	if user == uuid.Nil || id == uuid.Nil {
		return domain.HistorySession{}, domain.ErrInvalid
	}
	return scanHistorySession(p.pool.QueryRow(ctx, `SELECT `+historySessionColumns+` FROM history_sessions WHERE id=$1 AND user_id=$2 AND deleted_at IS NULL`, id, user))
}

// ListHistorySessions returns owned live sessions, newest first.
func (p *Postgres) ListHistorySessions(ctx context.Context, user uuid.UUID, limit, offset int) ([]domain.HistorySession, error) {
	if user == uuid.Nil || limit < 1 || limit > 1000 || offset < 0 {
		return nil, domain.ErrInvalid
	}
	rows, err := p.pool.Query(ctx, `SELECT `+historySessionColumns+` FROM history_sessions WHERE user_id=$1 AND deleted_at IS NULL ORDER BY created_at DESC,id DESC LIMIT $2 OFFSET $3`, user, limit, offset)
	if err != nil {
		return nil, storeErr(err)
	}
	defer rows.Close()
	out := []domain.HistorySession{}
	for rows.Next() {
		s, err := scanHistorySession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, storeErr(rows.Err())
}

// ListHistoryTurns returns the live encrypted turns of one owned live
// session, newest first. Ciphertext is returned for owner or admin
// decryption and must never be logged.
func (p *Postgres) ListHistoryTurns(ctx context.Context, user, session uuid.UUID, limit, offset int) ([]domain.EncryptedTurn, error) {
	if user == uuid.Nil || session == uuid.Nil || limit < 1 || limit > 1000 || offset < 0 {
		return nil, domain.ErrInvalid
	}
	if _, err := p.HistorySessionByID(ctx, user, session); err != nil {
		return nil, err
	}
	rows, err := p.pool.Query(ctx, `SELECT `+historyTurnColumns+` FROM history_turns WHERE user_id=$1 AND session_id=$2 AND deleted_at IS NULL ORDER BY created_at DESC,id DESC LIMIT $3 OFFSET $4`, user, session, limit, offset)
	if err != nil {
		return nil, storeErr(err)
	}
	defer rows.Close()
	out := []domain.EncryptedTurn{}
	for rows.Next() {
		turn, err := scanHistoryTurn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, turn)
	}
	return out, storeErr(rows.Err())
}

// DeleteHistorySession tombstones an owned session and clears the stored
// ciphertext of every live turn in it. Deleting is idempotent: an already
// tombstoned session stays deleted with its original timestamp, and the
// tombstone always wins over concurrent appends serialized by the per-user
// lock.
func (p *Postgres) DeleteHistorySession(ctx context.Context, user, id uuid.UUID, now time.Time) error {
	if user == uuid.Nil || id == uuid.Nil || now.IsZero() {
		return domain.ErrInvalid
	}
	return p.tx(ctx, func(t pgx.Tx) error {
		if err := lockHistoryUser(ctx, t, user); err != nil {
			return err
		}
		session, err := scanHistorySession(t.QueryRow(ctx, `SELECT `+historySessionColumns+` FROM history_sessions WHERE id=$1 AND user_id=$2 FOR UPDATE`, id, user))
		if err != nil {
			return err
		}
		if session.DeletedAt != nil {
			return nil
		}
		deletedAt := now.UTC()
		if _, err := t.Exec(ctx, `UPDATE history_turns SET nonce=NULL,ciphertext=NULL,deleted_at=GREATEST($3::timestamptz,created_at) WHERE session_id=$1 AND user_id=$2 AND deleted_at IS NULL`, id, user, deletedAt); err != nil {
			return storeErr(err)
		}
		if err := tombstoneSessionRecordings(ctx, t, user, id, deletedAt); err != nil {
			return err
		}
		_, err = t.Exec(ctx, `UPDATE history_sessions SET project_id=NULL,deleted_at=GREATEST($3::timestamptz,created_at) WHERE id=$1 AND user_id=$2`, id, user, deletedAt)
		return storeErr(err)
	})
}

// ApplyHistoryOperation applies one owner mutation. See ApplyHistoryOperations.
func (p *Postgres) ApplyHistoryOperation(ctx context.Context, x domain.HistoryOperationParams) (int64, error) {
	cursors, err := p.ApplyHistoryOperations(ctx, []domain.HistoryOperationParams{x})
	if err != nil {
		return 0, err
	}
	return cursors[0], nil
}

// ApplyHistoryOperations applies one user's mutations in order, writes their
// ordered change records, and remembers the operation UUIDs. Tombstones are
// retained so an offline upsert can never resurrect a deleted session.
//
// Everything runs in one transaction, so a push of a hundred operations locks,
// counts and commits once instead of a hundred times. It stops at the first
// operation that is refused: those before it are kept, and their cursors are
// returned together with the refusal. After any other error nothing is kept.
func (p *Postgres) ApplyHistoryOperations(ctx context.Context, operations []domain.HistoryOperationParams) ([]int64, error) {
	if len(operations) == 0 {
		return nil, domain.ErrInvalid
	}
	user := operations[0].UserID
	if !validHistoryOperation(operations[0]) {
		return nil, domain.ErrInvalid
	}
	batch := historyBatch{user: user}
	var refusal error
	err := p.tx(ctx, func(t pgx.Tx) error {
		if err := lockHistoryUser(ctx, t, user); err != nil {
			return err
		}
		// Anything written after an account deletion would never be cleared.
		// The lock keeps the answer true for the whole push.
		if err := accountOpen(ctx, t, user); err != nil {
			return err
		}
		for _, x := range operations {
			err := batch.apply(ctx, t, x)
			if historyRefusal(err) {
				refusal = err
				break
			}
			if err != nil {
				return err
			}
		}
		return batch.dropSupersededChanges(ctx, t)
	})
	if err != nil {
		return nil, err
	}
	return batch.cursors, refusal
}

// historyRefusal reports whether err is a verdict on one operation, as opposed
// to a failure of the database or the account. applyOne reaches every such
// verdict before its first write, so what was applied earlier can be kept. A
// constraint violation also reads as a conflict, but it aborts the transaction
// and then the commit fails.
func historyRefusal(err error) bool {
	for _, refusal := range []error{domain.ErrInvalid, domain.ErrNotFound, domain.ErrConflict, domain.ErrHistoryLimitExceeded} {
		if errors.Is(err, refusal) {
			return true
		}
	}
	return false
}

// historyBatch is the state of one ApplyHistoryOperations transaction. The live
// totals are counted when a cap first needs them and then kept up to date;
// they stay right because the per-user lock is held.
type historyBatch struct {
	user                    uuid.UUID
	cursors                 []int64
	liveSessions, liveTurns *int
	deletedSessions         []uuid.UUID
	deleteCursors           []int64
}

// below refuses one more record when the user already has limit live ones.
func (b *historyBatch) below(ctx context.Context, t pgx.Tx, live **int, table string, limit int) error {
	if *live == nil {
		var count int
		if err := t.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE user_id=$1 AND deleted_at IS NULL`, b.user).Scan(&count); err != nil {
			return storeErr(err)
		}
		*live = &count
	}
	if **live >= limit {
		return domain.ErrHistoryLimitExceeded
	}
	return nil
}

// dropSupersededChanges removes the older changes of the sessions deleted in
// this push. A reader at an older cursor would find only tombstones behind
// them, and the deletion's own change already says everything: clients remove
// the whole session on it. Without this, deleted history would be sent to
// every new device for as long as the account exists.
func (b *historyBatch) dropSupersededChanges(ctx context.Context, t pgx.Tx) error {
	if len(b.deletedSessions) == 0 {
		return nil
	}
	last := b.deleteCursors[len(b.deleteCursors)-1]
	_, err := t.Exec(ctx, `DELETE FROM history_changes WHERE user_id=$1 AND cursor<$2 AND session_id=ANY($3) AND cursor<>ALL($4)`, b.user, last, b.deletedSessions, b.deleteCursors)
	return storeErr(err)
}

func (b *historyBatch) apply(ctx context.Context, t pgx.Tx, x domain.HistoryOperationParams) error {
	if x.UserID != b.user || !validHistoryOperation(x) {
		return domain.ErrInvalid
	}
	cursor, err := b.applyOne(ctx, t, x)
	if err == nil {
		b.cursors = append(b.cursors, cursor)
	}
	return err
}

func (b *historyBatch) applyOne(ctx context.Context, t pgx.Tx, x domain.HistoryOperationParams) (int64, error) {
	var existingUser uuid.UUID
	var cursor int64
	err := t.QueryRow(ctx, `SELECT user_id,cursor FROM history_operations WHERE operation_id=$1`, x.OperationID).Scan(&existingUser, &cursor)
	if err == nil {
		if existingUser != x.UserID {
			return 0, domain.ErrNotFound
		}
		return cursor, nil
	}
	if !errors.Is(storeErr(err), domain.ErrNotFound) {
		return 0, storeErr(err)
	}
	now := x.Now.UTC()
	var actionTurn any
	if x.TurnID != nil {
		actionTurn = *x.TurnID
	}
	switch x.Kind {
	case domain.HistoryTurnUpsert:
		if err := b.upsertTurn(ctx, t, x, now); err != nil {
			return 0, err
		}
	case domain.HistorySessionDelete:
		var owner uuid.UUID
		err := t.QueryRow(ctx, `SELECT user_id FROM history_sessions WHERE id=$1 FOR UPDATE`, x.SessionID).Scan(&owner)
		if err == nil && owner != x.UserID {
			return 0, domain.ErrNotFound
		}
		if err != nil && !errors.Is(storeErr(err), domain.ErrNotFound) {
			return 0, storeErr(err)
		}
		if errors.Is(storeErr(err), domain.ErrNotFound) {
			if _, err := t.Exec(ctx, `INSERT INTO history_sessions(id,user_id,created_at,deleted_at) VALUES($1,$2,$3,$3)`, x.SessionID, x.UserID, now); err != nil {
				return 0, storeErr(err)
			}
		} else {
			if _, err := t.Exec(ctx, `UPDATE history_turns SET nonce=NULL,ciphertext=NULL,deleted_at=COALESCE(deleted_at,GREATEST($3::timestamptz,created_at)) WHERE session_id=$1 AND user_id=$2 AND deleted_at IS NULL`, x.SessionID, x.UserID, now); err != nil {
				return 0, storeErr(err)
			}
			if _, err := t.Exec(ctx, `UPDATE history_sessions SET title_key_version=NULL,title_nonce=NULL,title_ciphertext=NULL,title_updated_at=NULL,project_id=NULL,deleted_at=COALESCE(deleted_at,GREATEST($3::timestamptz,created_at)) WHERE id=$1 AND user_id=$2`, x.SessionID, x.UserID, now); err != nil {
				return 0, storeErr(err)
			}
		}
		if err := tombstoneSessionRecordings(ctx, t, x.UserID, x.SessionID, now); err != nil {
			return 0, err
		}
	case domain.HistoryTitlePatch:
		var deleted *time.Time
		err := t.QueryRow(ctx, `SELECT deleted_at FROM history_sessions WHERE id=$1 AND user_id=$2 FOR UPDATE`, x.SessionID, x.UserID).Scan(&deleted)
		if err != nil {
			return 0, storeErr(err)
		}
		if deleted != nil {
			return 0, domain.ErrConflict
		}
		if _, err := t.Exec(ctx, `UPDATE history_sessions SET title_key_version=$3,title_nonce=$4,title_ciphertext=$5,title_updated_at=$6 WHERE id=$1 AND user_id=$2`, x.SessionID, x.UserID, x.KeyVersion, x.TitleNonce, x.TitleCiphertext, now); err != nil {
			return 0, storeErr(err)
		}
	case domain.HistoryProjectUpsert, domain.HistoryProjectDelete:
		if err := applyHistoryProject(ctx, t, x, now); err != nil {
			return 0, err
		}
	case domain.HistorySessionMove:
		if err := moveHistorySession(ctx, t, x); err != nil {
			return 0, err
		}
	}
	var actionSession, actionProject any
	if x.SessionID != uuid.Nil {
		actionSession = x.SessionID
	}
	if x.ProjectID != nil {
		actionProject = *x.ProjectID
	}
	if err := t.QueryRow(ctx, `INSERT INTO history_changes(user_id,session_id,turn_id,project_id,action,created_at) VALUES($1,$2,$3,$4,$5,$6) RETURNING cursor`, x.UserID, actionSession, actionTurn, actionProject, x.Kind, now).Scan(&cursor); err != nil {
		return 0, storeErr(err)
	}
	if x.Kind == domain.HistorySessionDelete {
		b.liveSessions, b.liveTurns = nil, nil
		b.deletedSessions = append(b.deletedSessions, x.SessionID)
		b.deleteCursors = append(b.deleteCursors, cursor)
	}
	_, err = t.Exec(ctx, `INSERT INTO history_operations(operation_id,user_id,cursor,created_at) VALUES($1,$2,$3,$4)`, x.OperationID, x.UserID, cursor, now)
	return cursor, storeErr(err)
}

// upsertTurn stores a turn, and its session with the first one. Everything that
// can refuse it is checked before either is written.
func (b *historyBatch) upsertTurn(ctx context.Context, t pgx.Tx, x domain.HistoryOperationParams, now time.Time) error {
	var owner uuid.UUID
	var deleted *time.Time
	err := t.QueryRow(ctx, `SELECT user_id,deleted_at FROM history_sessions WHERE id=$1 FOR UPDATE`, x.SessionID).Scan(&owner, &deleted)
	newSession := errors.Is(storeErr(err), domain.ErrNotFound)
	switch {
	case err != nil && !newSession:
		return storeErr(err)
	case !newSession && owner != x.UserID:
		return domain.ErrNotFound
	case deleted != nil:
		return domain.ErrConflict
	}
	var existingSession uuid.UUID
	err = t.QueryRow(ctx, `SELECT session_id FROM history_turns WHERE id=$1`, *x.TurnID).Scan(&existingSession)
	newTurn := errors.Is(storeErr(err), domain.ErrNotFound)
	switch {
	case err != nil && !newTurn:
		return storeErr(err)
	case !newTurn && existingSession != x.SessionID:
		return domain.ErrConflict
	}
	// A turn cannot exist without its session, so a known turn needs no write.
	if !newTurn {
		return nil
	}
	if newSession {
		if err := b.below(ctx, t, &b.liveSessions, "history_sessions", domain.HistoryMaxLiveSessions); err != nil {
			return err
		}
	}
	if err := b.below(ctx, t, &b.liveTurns, "history_turns", domain.HistoryMaxLiveTurns); err != nil {
		return err
	}
	if newSession {
		if _, err := t.Exec(ctx, `INSERT INTO history_sessions(id,user_id,created_at) VALUES($1,$2,$3)`, x.SessionID, x.UserID, now); err != nil {
			return storeErr(err)
		}
		*b.liveSessions++
	}
	if _, err := t.Exec(ctx, `INSERT INTO history_turns(id,user_id,session_id,key_version,nonce,ciphertext,created_at) VALUES($1,$2,$3,$4,$5,$6,$7)`, *x.TurnID, x.UserID, x.SessionID, x.KeyVersion, x.Nonce, x.Ciphertext, now); err != nil {
		return storeErr(err)
	}
	*b.liveTurns++
	return nil
}

func (p *Postgres) ListHistoryChanges(ctx context.Context, user uuid.UUID, after int64, limit int) ([]domain.HistoryChange, error) {
	if user == uuid.Nil || after < 0 || limit < 1 || limit > 100 {
		return nil, domain.ErrInvalid
	}
	rows, err := p.pool.Query(ctx, `SELECT cursor,session_id,turn_id,project_id FROM history_changes WHERE user_id=$1 AND cursor>$2 ORDER BY cursor ASC LIMIT $3`, user, after, limit)
	if err != nil {
		return nil, storeErr(err)
	}
	defer rows.Close()
	out := []domain.HistoryChange{}
	for rows.Next() {
		var value domain.HistoryChange
		var session *uuid.UUID
		if err := rows.Scan(&value.Cursor, &session, &value.TurnID, &value.ProjectID); err != nil {
			return nil, storeErr(err)
		}
		if session != nil {
			value.SessionID = *session
		}
		out = append(out, value)
	}
	return out, storeErr(rows.Err())
}

// historyRecordsByID runs one query for all ids and keys the rows by id. The
// query takes the user as $1 and the ids as $2.
func historyRecordsByID[T any](ctx context.Context, p *Postgres, query string, user uuid.UUID, ids []uuid.UUID, scan func(pgx.Row) (T, error), key func(T) uuid.UUID) (map[uuid.UUID]T, error) {
	if user == uuid.Nil || len(ids) > 1000 {
		return nil, domain.ErrInvalid
	}
	out := make(map[uuid.UUID]T, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := p.pool.Query(ctx, query, user, ids)
	if err != nil {
		return nil, storeErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		value, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out[key(value)] = value
	}
	return out, storeErr(rows.Err())
}

func (p *Postgres) HistorySessionsIncludingDeleted(ctx context.Context, user uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]domain.HistorySession, error) {
	return historyRecordsByID(ctx, p, `SELECT `+historySessionColumns+` FROM history_sessions WHERE user_id=$1 AND id=ANY($2)`, user, ids, scanHistorySession, func(value domain.HistorySession) uuid.UUID { return value.ID })
}

func (p *Postgres) HistoryTurnsIncludingDeleted(ctx context.Context, user uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]domain.EncryptedTurn, error) {
	return historyRecordsByID(ctx, p, `SELECT `+historyTurnColumns+` FROM history_turns WHERE user_id=$1 AND id=ANY($2)`, user, ids, scanHistoryTurn, func(value domain.EncryptedTurn) uuid.UUID { return value.ID })
}

func (p *Postgres) HistoryProjectsIncludingDeleted(ctx context.Context, user uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]domain.HistoryProject, error) {
	return historyRecordsByID(ctx, p, `SELECT `+historyProjectColumns+` FROM history_projects WHERE user_id=$1 AND id=ANY($2)`, user, ids, scanHistoryProject, func(value domain.HistoryProject) uuid.UUID { return value.ID })
}

// applyHistoryProject upserts or tombstones a project inside the caller's
// per-user transaction. Last writer (server receipt order) wins. A tombstone
// is final: a stale upsert after delete is accepted as a no-op so offline
// clients never wedge, and the recorded change lets them learn of the delete.
// Deleting clears every session's assignment but keeps the sessions.
func applyHistoryProject(ctx context.Context, t pgx.Tx, x domain.HistoryOperationParams, now time.Time) error {
	project := *x.ProjectID
	var owner uuid.UUID
	var deleted *time.Time
	err := t.QueryRow(ctx, `SELECT user_id,deleted_at FROM history_projects WHERE id=$1 FOR UPDATE`, project).Scan(&owner, &deleted)
	missing := errors.Is(storeErr(err), domain.ErrNotFound)
	if err != nil && !missing {
		return storeErr(err)
	}
	if !missing && owner != x.UserID {
		return domain.ErrNotFound
	}
	if !missing && deleted != nil {
		return nil
	}
	if x.Kind == domain.HistoryProjectDelete {
		if missing {
			_, err := t.Exec(ctx, `INSERT INTO history_projects(id,user_id,created_at,updated_at,deleted_at) VALUES($1,$2,$3,$3,$3)`, project, x.UserID, now)
			return storeErr(err)
		}
		if _, err := t.Exec(ctx, `UPDATE history_sessions SET project_id=NULL WHERE user_id=$1 AND project_id=$2`, x.UserID, project); err != nil {
			return storeErr(err)
		}
		_, err := t.Exec(ctx, `UPDATE history_projects SET key_version=NULL,nonce=NULL,ciphertext=NULL,updated_at=$3,deleted_at=GREATEST($3::timestamptz,created_at) WHERE id=$1 AND user_id=$2`, project, x.UserID, now)
		return storeErr(err)
	}
	if missing {
		var live int
		if err := t.QueryRow(ctx, `SELECT count(*) FROM history_projects WHERE user_id=$1 AND deleted_at IS NULL`, x.UserID).Scan(&live); err != nil {
			return storeErr(err)
		}
		if live >= domain.HistoryMaxLiveProjects {
			return domain.ErrHistoryLimitExceeded
		}
		_, err := t.Exec(ctx, `INSERT INTO history_projects(id,user_id,key_version,nonce,ciphertext,created_at,updated_at) VALUES($1,$2,$3,$4,$5,$6,$6)`, project, x.UserID, x.KeyVersion, x.Nonce, x.Ciphertext, now)
		return storeErr(err)
	}
	_, err = t.Exec(ctx, `UPDATE history_projects SET key_version=$3,nonce=$4,ciphertext=$5,updated_at=$6 WHERE id=$1 AND user_id=$2`, project, x.UserID, x.KeyVersion, x.Nonce, x.Ciphertext, now)
	return storeErr(err)
}

// moveHistorySession assigns a live session to a live project of the same
// owner, or clears the assignment. Moving a deleted session, or into a deleted
// project, is a no-op for the same offline-client reason as above.
func moveHistorySession(ctx context.Context, t pgx.Tx, x domain.HistoryOperationParams) error {
	var deleted *time.Time
	if err := t.QueryRow(ctx, `SELECT deleted_at FROM history_sessions WHERE id=$1 AND user_id=$2 FOR UPDATE`, x.SessionID, x.UserID).Scan(&deleted); err != nil {
		return storeErr(err)
	}
	if deleted != nil {
		return nil
	}
	if x.ProjectID == nil {
		_, err := t.Exec(ctx, `UPDATE history_sessions SET project_id=NULL WHERE id=$1 AND user_id=$2`, x.SessionID, x.UserID)
		return storeErr(err)
	}
	var projectDeleted *time.Time
	if err := t.QueryRow(ctx, `SELECT deleted_at FROM history_projects WHERE id=$1 AND user_id=$2 FOR SHARE`, *x.ProjectID, x.UserID).Scan(&projectDeleted); err != nil {
		return storeErr(err)
	}
	if projectDeleted != nil {
		return nil
	}
	_, err := t.Exec(ctx, `UPDATE history_sessions SET project_id=$3 WHERE id=$1 AND user_id=$2`, x.SessionID, x.UserID, *x.ProjectID)
	return storeErr(err)
}

// AdminHistory records the explicit full-history access before returning any
// encrypted payload. The audit row and read share one transaction.
func (p *Postgres) AdminHistory(ctx context.Context, admin, user uuid.UUID) ([]domain.HistorySession, []domain.EncryptedTurn, error) {
	if admin == uuid.Nil || user == uuid.Nil {
		return nil, nil, domain.ErrInvalid
	}
	var sessions []domain.HistorySession
	var turns []domain.EncryptedTurn
	err := p.tx(ctx, func(t pgx.Tx) error {
		if _, err := t.Exec(ctx, `INSERT INTO audit_logs(admin_id,action,target_type,target_id,metadata) VALUES($1,'history.read','history',$2,'{}'::jsonb)`, admin, user); err != nil {
			return storeErr(err)
		}
		rows, err := t.Query(ctx, `SELECT `+historySessionColumns+` FROM history_sessions WHERE user_id=$1 ORDER BY created_at DESC,id DESC`, user)
		if err != nil {
			return storeErr(err)
		}
		for rows.Next() {
			value, err := scanHistorySession(rows)
			if err != nil {
				rows.Close()
				return err
			}
			sessions = append(sessions, value)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return storeErr(err)
		}
		rows.Close()
		rows, err = t.Query(ctx, `SELECT `+historyTurnColumns+` FROM history_turns WHERE user_id=$1 ORDER BY created_at ASC,id ASC`, user)
		if err != nil {
			return storeErr(err)
		}
		defer rows.Close()
		for rows.Next() {
			value, err := scanHistoryTurn(rows)
			if err != nil {
				return err
			}
			turns = append(turns, value)
		}
		return storeErr(rows.Err())
	})
	return sessions, turns, err
}
