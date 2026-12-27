package store

import (
	"context"
	"errors"
	"strings"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/jackc/pgx/v5"
)

// AppleSignIn finds the account linked to an Apple subject or creates one,
// with the same 3-day trial as password registration, in one transaction.
//
// It never links an Apple identity to an existing password account by email:
// a verified Apple email that already belongs to another account returns
// ErrConflict, and the client asks the user to sign in with that account.
func (p *Postgres) AppleSignIn(ctx context.Context, x domain.AppleSignInParams) (domain.AppleSignInResult, error) {
	var result domain.AppleSignInResult
	subject := strings.TrimSpace(x.Subject)
	now := x.Now.UTC()
	if subject == "" || len(subject) > 255 || subject != x.Subject || x.Username == "" || x.PasswordHash == "" || now.IsZero() {
		return result, domain.ErrInvalid
	}
	email := ""
	if x.Email != "" {
		parsed, err := domain.ParseEmail(x.Email)
		if err != nil {
			return result, err
		}
		email = parsed.String()
	}
	err := p.tx(ctx, func(t pgx.Tx) error {
		// Serialize concurrent first sign-ins for the same Apple user.
		if _, err := t.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "apple:"+subject); err != nil {
			return storeErr(err)
		}
		var u domain.User
		var disabled bool
		err := t.QueryRow(ctx, `SELECT u.id,COALESCE(u.username,''),COALESCE(u.phone,''),u.email,u.role,u.created_at,u.auth_version,u.disabled_at IS NOT NULL
			FROM apple_identities a JOIN users u ON u.id=a.user_id WHERE a.subject=$1`, subject).
			Scan(&u.ID, &u.Username, &u.Phone, &u.Email, &u.Role, &u.CreatedAt, &u.AuthVersion, &disabled)
		switch {
		case err == nil:
			if disabled {
				return domain.ErrForbidden
			}
			if _, err := t.Exec(ctx, `UPDATE apple_identities SET last_login_at=GREATEST(last_login_at,$2) WHERE subject=$1`, subject, now); err != nil {
				return storeErr(err)
			}
			u.Email = publicEmail(u.Email)
			result = domain.AppleSignInResult{User: u}
			return nil
		case !errors.Is(err, pgx.ErrNoRows):
			return storeErr(err)
		}

		loginEmail := email
		if loginEmail == "" {
			loginEmail = domain.AppleReservedEmail(subject)
		} else {
			var exists bool
			if err := t.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE email=$1)`, loginEmail).Scan(&exists); err != nil {
				return storeErr(err)
			}
			if exists {
				return domain.ErrConflict
			}
		}
		created, _, err := registerTx(ctx, t, domain.RegisterParams{Username: x.Username, Email: loginEmail, PasswordHash: x.PasswordHash, Now: now})
		if err != nil {
			return err
		}
		if _, err := t.Exec(ctx, `INSERT INTO apple_identities(subject,user_id,email,created_at,last_login_at) VALUES($1,$2,NULLIF($3,''),$4,$4)`, subject, created.ID, email, now); err != nil {
			return storeErr(err)
		}
		if email != "" {
			// Apple only shares an address here that it verified itself.
			if _, err := t.Exec(ctx, `UPDATE users SET email_verified_at=$2 WHERE id=$1`, created.ID, now); err != nil {
				return storeErr(err)
			}
		}
		created.Email = publicEmail(created.Email)
		result = domain.AppleSignInResult{User: created, Created: true}
		return nil
	})
	return result, err
}
