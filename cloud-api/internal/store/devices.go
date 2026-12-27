package store

import (
	"context"
	"errors"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// RecordDevice, SignOutDevice and SignOutOtherDevices all take the per-user
// advisory lock first, so they run one at a time for a user and always lock
// in the same order (advisory lock, then rows); before, recording took token
// rows then the device row while signing out took them the other way round,
// and the two could deadlock.
func (p *Postgres) RecordDevice(ctx context.Context, user, family uuid.UUID, d domain.DeviceInfo, now time.Time) error {
	return p.tx(ctx, func(t pgx.Tx) error {
		if err := lockUserSessionArbitration(ctx, t, user); err != nil {
			return err
		}
		// A refresh that raced a remote sign-out finishes after it: its family
		// is revoked by now, and recording it would list the device again.
		var live bool
		if err := t.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM refresh_tokens WHERE user_id=$1 AND family_id=$2 AND revoked_at IS NULL AND expires_at>$3)`, user, family, now.UTC()).Scan(&live); err != nil {
			return storeErr(err)
		}
		if !live {
			return nil
		}
		// A family gains a row on every refresh and rotation already copies
		// the link, so only rows still unlinked (or linked elsewhere) are
		// rewritten instead of the whole family each time.
		if _, err := t.Exec(ctx, `UPDATE refresh_tokens SET install_id=$3 WHERE user_id=$1 AND family_id=$2 AND install_id IS DISTINCT FROM $3`, user, family, d.InstallID); err != nil {
			return storeErr(err)
		}
		// A device that reports its details reports all of them, so virtual is
		// replaced rather than kept: a missing header means real hardware.
		_, err := t.Exec(ctx, `INSERT INTO user_devices(user_id,install_id,last_seen_at,platform,model,app_version,virtual) VALUES($1,$2,$3,NULLIF($4,''),NULLIF($5,''),NULLIF($6,''),NULLIF($7,''))
			ON CONFLICT(user_id,install_id) DO UPDATE SET last_seen_at=GREATEST(user_devices.last_seen_at,EXCLUDED.last_seen_at),
			platform=COALESCE(EXCLUDED.platform,user_devices.platform), model=COALESCE(EXCLUDED.model,user_devices.model),
			app_version=COALESCE(EXCLUDED.app_version,user_devices.app_version),
			virtual=CASE WHEN EXCLUDED.platform IS NULL THEN user_devices.virtual ELSE EXCLUDED.virtual END, signed_out_at=NULL`,
			user, d.InstallID, now.UTC(), d.Platform, d.Model, d.AppVersion, d.Virtual)
		return storeErr(err)
	})
}

func (p *Postgres) SignOutDevice(ctx context.Context, user, device uuid.UUID, now time.Time) error {
	return p.tx(ctx, func(t pgx.Tx) error {
		if err := lockUserSessionArbitration(ctx, t, user); err != nil {
			return err
		}
		var install string
		err := t.QueryRow(ctx, `SELECT install_id FROM user_devices WHERE id=$1 AND user_id=$2 AND signed_out_at IS NULL FOR UPDATE`, device, user).Scan(&install)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNotFound
		}
		if err != nil {
			return storeErr(err)
		}
		if err := signOutInstalls(ctx, t, user, `install_id=$3`, install, now); err != nil {
			return err
		}
		if err := awaitRotations(ctx, t, user, `install_id=$2`, install); err != nil {
			return err
		}
		_, err = t.Exec(ctx, `UPDATE refresh_tokens SET revoked_at=COALESCE(revoked_at,GREATEST($3::timestamptz,created_at)) WHERE user_id=$1 AND install_id=$2 AND revoked_at IS NULL`, user, install, now.UTC())
		return storeErr(err)
	})
}

func (p *Postgres) SignOutOtherDevices(ctx context.Context, user uuid.UUID, keepHash []byte, keepInstall string, now time.Time) error {
	return p.tx(ctx, func(t pgx.Tx) error {
		if err := lockUserSessionArbitration(ctx, t, user); err != nil {
			return err
		}
		var family uuid.UUID
		err := t.QueryRow(ctx, `SELECT family_id FROM refresh_tokens WHERE token_hash=$1 AND user_id=$2 AND revoked_at IS NULL AND expires_at>$3 FOR UPDATE`, keepHash, user, now.UTC()).Scan(&family)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrUnauthorized
		}
		if err != nil {
			return storeErr(err)
		}
		if _, err := t.Exec(ctx, `UPDATE refresh_tokens SET install_id=$3 WHERE user_id=$1 AND family_id=$2 AND install_id IS DISTINCT FROM $3`, user, family, keepInstall); err != nil {
			return storeErr(err)
		}
		if err := signOutInstalls(ctx, t, user, `install_id<>$3`, keepInstall, now); err != nil {
			return err
		}
		if err := awaitRotations(ctx, t, user, `family_id<>$2`, family); err != nil {
			return err
		}
		// Every other family goes, including ones no device was ever linked
		// to (signed in by an app version that did not report its device).
		_, err = t.Exec(ctx, `UPDATE refresh_tokens SET revoked_at=COALESCE(revoked_at,GREATEST($3::timestamptz,created_at)) WHERE user_id=$1 AND family_id<>$2 AND revoked_at IS NULL`, user, family, now.UTC())
		return storeErr(err)
	})
}

// awaitRotations locks the live refresh tokens the sign-out is about to
// revoke. A refresh already rotating one of them holds its row; waiting here
// lets that rotation commit first, so the revoking UPDATE that follows (a new
// statement, so a new snapshot) also sees the token the rotation inserted.
// Without it the freshly issued token escaped the sign-out. match compares
// with $2.
func awaitRotations(ctx context.Context, t pgx.Tx, user uuid.UUID, match string, value any) error {
	rows, err := t.Query(ctx, `SELECT id FROM refresh_tokens WHERE user_id=$1 AND `+match+` AND revoked_at IS NULL FOR UPDATE`, user, value)
	if err != nil {
		return storeErr(err)
	}
	defer rows.Close()
	for rows.Next() {
	}
	return storeErr(rows.Err())
}

// signOutInstalls revokes the matching devices' active translation sessions
// and hides them from the device list. match compares install_id with $3.
func signOutInstalls(ctx context.Context, t pgx.Tx, user uuid.UUID, match, install string, now time.Time) error {
	if _, err := t.Exec(ctx, `UPDATE translation_sessions SET revoked_at=COALESCE(revoked_at,GREATEST($2::timestamptz,created_at)), termination_reason=COALESCE(termination_reason,$4)
		WHERE user_id=$1 AND `+match+` AND expires_at>$2 AND ended_at IS NULL AND revoked_at IS NULL`, user, now.UTC(), install, string(domain.TerminationRevoked)); err != nil {
		return storeErr(err)
	}
	_, err := t.Exec(ctx, `UPDATE user_devices SET signed_out_at=$2 WHERE user_id=$1 AND `+match+` AND signed_out_at IS NULL`, user, now.UTC(), install)
	return storeErr(err)
}
