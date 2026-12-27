package store

import (
	"context"
	"errors"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (p *Postgres) TranslationPreferences(ctx context.Context, user uuid.UUID) (domain.TranslationPreferences, error) {
	var x domain.TranslationPreferences
	err := p.pool.QueryRow(ctx, `SELECT start_mode,language_pairs,updated_at FROM translation_preferences WHERE user_id=$1`, user).
		Scan(&x.StartMode, &x.LanguagePairs, &x.UpdatedAt)
	// The same text as the answer to the save, whatever zone the server is in.
	x.UpdatedAt = x.UpdatedAt.UTC()
	return x, storeErr(err)
}

func (p *Postgres) SaveTranslationPreferences(ctx context.Context, user uuid.UUID, x domain.TranslationPreferences, base *time.Time) error {
	if user == uuid.Nil || x.UpdatedAt.IsZero() || x.Validate() != nil {
		return domain.ErrInvalid
	}
	return p.tx(ctx, func(t pgx.Tx) error {
		// Serialized with account deletion, so nothing is saved after it, and
		// with the other devices of the account.
		if err := lockUserSessionArbitration(ctx, t, user); err != nil {
			return err
		}
		if err := accountOpen(ctx, t, user); err != nil {
			return err
		}
		if base != nil {
			var at time.Time
			err := t.QueryRow(ctx, `SELECT updated_at FROM translation_preferences WHERE user_id=$1`, user).Scan(&at)
			if errors.Is(err, pgx.ErrNoRows) || err == nil && !at.Equal(*base) {
				return domain.ErrConflict
			}
			if err != nil {
				return storeErr(err)
			}
		}
		_, err := t.Exec(ctx, `INSERT INTO translation_preferences(user_id,start_mode,language_pairs,updated_at) VALUES($1,$2,$3,$4)
ON CONFLICT (user_id) DO UPDATE SET start_mode=EXCLUDED.start_mode,language_pairs=EXCLUDED.language_pairs,updated_at=EXCLUDED.updated_at`,
			user, x.StartMode, x.LanguagePairs, x.UpdatedAt.UTC())
		return storeErr(err)
	})
}
