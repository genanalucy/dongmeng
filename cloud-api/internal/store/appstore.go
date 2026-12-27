package store

import (
	"context"
	"errors"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const appStoreSubscriptionColumns = `original_transaction_id,user_id,entitlement_id,product_id,plan,environment,expires_at,revoked_at`

func scanAppStoreSubscription(row pgx.Row) (domain.AppStoreSubscription, error) {
	var s domain.AppStoreSubscription
	err := row.Scan(&s.OriginalTransactionID, &s.UserID, &s.EntitlementID, &s.ProductID, &s.Plan, &s.Environment, &s.ExpiresAt, &s.RevokedAt)
	return s, storeErr(err)
}

// ApplyAppStoreTransaction records one verified App Store transaction and
// keeps the subscription's entitlement in step with it.
//
//   - The first submission binds the subscription to an account; a later
//     submission from another account returns ErrConflict, unless the first
//     account was deleted: then the subscription moves to the new one.
//   - A client submission whose appAccountToken names another account returns
//     ErrForbidden, with the same exception. Apple keeps the token of the
//     original purchase forever, so it can name a deleted account.
//   - A server notification (UserID nil) for a subscription nobody bound yet
//     binds it to the appAccountToken account when that account exists, and
//     otherwise returns ErrNotFound.
//   - The transaction bought last decides, even when it ends sooner: moving
//     from a yearly to a monthly plan does. Earlier ones arriving late, their
//     refunds included, change nothing.
//   - A refund of that last transaction revokes the entitlement. A newer
//     purchase restores it, and so does the same transaction when Apple signed
//     it without a revocation after the refund (a reversed refund). A copy
//     signed before the refund does not.
func (p *Postgres) ApplyAppStoreTransaction(ctx context.Context, x domain.ApplyAppStoreTransactionParams) (domain.AppStoreSubscription, error) {
	var result domain.AppStoreSubscription
	if !x.Valid() {
		return result, domain.ErrInvalid
	}
	now := x.Now.UTC()
	purchased, expires := x.PurchasedAt.UTC(), x.ExpiresAt.UTC()
	var revoked *time.Time
	if x.RevokedAt != nil {
		value := x.RevokedAt.UTC()
		revoked = &value
	}
	err := p.tx(ctx, func(t pgx.Tx) error {
		if _, err := t.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "appstore:"+x.OriginalTransactionID); err != nil {
			return storeErr(err)
		}
		if x.UserID != nil && x.AppAccountToken != nil && *x.AppAccountToken != *x.UserID {
			deleted, err := accountDeleted(ctx, t, *x.AppAccountToken)
			if err != nil {
				return err
			}
			if !deleted {
				return domain.ErrForbidden
			}
		}
		existing, err := scanAppStoreSubscription(t.QueryRow(ctx, `SELECT `+appStoreSubscriptionColumns+` FROM app_store_subscriptions WHERE original_transaction_id=$1 FOR UPDATE`, x.OriginalTransactionID))
		found := err == nil
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}

		var owner uuid.UUID
		switch {
		case found:
			owner = existing.UserID
			if x.UserID != nil && *x.UserID != owner {
				deleted, err := accountDeleted(ctx, t, owner)
				if err != nil {
					return err
				}
				if !deleted {
					return domain.ErrConflict
				}
				if existing, err = moveAppStoreSubscription(ctx, t, x.OriginalTransactionID, *x.UserID, now); err != nil {
					return err
				}
				owner = existing.UserID
			}
		case x.UserID != nil:
			owner = *x.UserID
		case x.AppAccountToken != nil:
			var active bool
			if err := t.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND disabled_at IS NULL)`, *x.AppAccountToken).Scan(&active); err != nil {
				return storeErr(err)
			}
			if !active {
				return domain.ErrNotFound
			}
			owner = *x.AppAccountToken
		default:
			return domain.ErrNotFound
		}

		if !found {
			var entitlementID uuid.UUID
			if err := t.QueryRow(ctx, `INSERT INTO entitlements(user_id,kind,starts_at,expires_at) VALUES($1,'subscription',$2,$3) RETURNING id`, owner, purchased, expires).Scan(&entitlementID); err != nil {
				return storeErr(err)
			}
			if revoked != nil {
				if _, err := t.Exec(ctx, `UPDATE entitlements SET revoked_at=GREATEST($2::timestamptz,created_at) WHERE id=$1`, entitlementID, *revoked); err != nil {
					return storeErr(err)
				}
			}
			row := t.QueryRow(ctx, `INSERT INTO app_store_subscriptions(original_transaction_id,user_id,entitlement_id,product_id,plan,environment,latest_transaction_id,purchased_at,period_starts_at,expires_at,revoked_at,created_at,updated_at)
				VALUES($1,$2,$3,$4,$5,$6,$7,$8,$8,$9,$10,$11,$11) RETURNING `+appStoreSubscriptionColumns,
				x.OriginalTransactionID, owner, entitlementID, x.ProductID, x.Plan, x.Environment, x.TransactionID, purchased, expires, revoked, now)
			result, err = scanAppStoreSubscription(row)
			return err
		}

		var latest string
		var boughtAt time.Time
		if err := t.QueryRow(ctx, `SELECT latest_transaction_id,period_starts_at FROM app_store_subscriptions WHERE original_transaction_id=$1`, x.OriginalTransactionID).Scan(&latest, &boughtAt); err != nil {
			return storeErr(err)
		}
		same := x.TransactionID == latest
		stale := false
		switch {
		case !same:
			stale = purchased.Before(boughtAt) || purchased.Equal(boughtAt) && expires.Before(existing.ExpiresAt)
		case revoked != nil:
			// Refund: revoke access, keep the longest known expiry.
			if expires.Before(existing.ExpiresAt) {
				expires = existing.ExpiresAt
			}
		case existing.RevokedAt != nil:
			stale = !x.SignedAt.After(*existing.RevokedAt)
		default:
			// Apple can extend a period that was already paid for.
			stale = !expires.After(existing.ExpiresAt)
		}
		if stale {
			result = existing
			_, err := t.Exec(ctx, `UPDATE app_store_subscriptions SET updated_at=GREATEST(updated_at,$2) WHERE original_transaction_id=$1`, x.OriginalTransactionID, now)
			return storeErr(err)
		}
		if _, err := t.Exec(ctx, `UPDATE entitlements SET expires_at=$3, revoked_at=CASE WHEN $4::timestamptz IS NULL THEN NULL ELSE GREATEST($4::timestamptz,created_at) END WHERE id=$1 AND user_id=$2`,
			existing.EntitlementID, owner, expires, revoked); err != nil {
			return storeErr(err)
		}
		// A new transaction starts a billing period at its own purchase date.
		if !same {
			boughtAt = purchased
		}
		row := t.QueryRow(ctx, `UPDATE app_store_subscriptions SET product_id=$2,plan=$3,environment=$4,latest_transaction_id=$5,expires_at=$6,revoked_at=$7,updated_at=GREATEST(updated_at,$8),
			period_starts_at=$9
			WHERE original_transaction_id=$1 RETURNING `+appStoreSubscriptionColumns,
			x.OriginalTransactionID, x.ProductID, x.Plan, x.Environment, x.TransactionID, expires, revoked, now, boughtAt)
		result, err = scanAppStoreSubscription(row)
		return err
	})
	return result, err
}

func accountDeleted(ctx context.Context, t pgx.Tx, user uuid.UUID) (bool, error) {
	var deleted bool
	err := t.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND deleted_at IS NOT NULL)`, user).Scan(&deleted)
	return deleted, storeErr(err)
}

// moveAppStoreSubscription gives a deleted account's subscription to another
// account, with an entitlement of its own for the same period. The deleted
// account keeps its revoked entitlement.
func moveAppStoreSubscription(ctx context.Context, t pgx.Tx, original string, to uuid.UUID, now time.Time) (domain.AppStoreSubscription, error) {
	var entitlementID uuid.UUID
	if err := t.QueryRow(ctx, `INSERT INTO entitlements(user_id,kind,starts_at,expires_at) SELECT $2::uuid,'subscription',purchased_at,expires_at FROM app_store_subscriptions WHERE original_transaction_id=$1 RETURNING id`, original, to).Scan(&entitlementID); err != nil {
		return domain.AppStoreSubscription{}, storeErr(err)
	}
	moved, err := scanAppStoreSubscription(t.QueryRow(ctx, `UPDATE app_store_subscriptions SET user_id=$2,entitlement_id=$3,updated_at=GREATEST(updated_at,$4) WHERE original_transaction_id=$1 RETURNING `+appStoreSubscriptionColumns, original, to, entitlementID, now))
	if err != nil || moved.RevokedAt == nil {
		return moved, err
	}
	// A refunded subscription stays refunded in its new account.
	_, err = t.Exec(ctx, `UPDATE entitlements SET revoked_at=GREATEST($2::timestamptz,created_at) WHERE id=$1`, entitlementID, *moved.RevokedAt)
	return moved, storeErr(err)
}

// CurrentAppStoreSubscription returns the best active subscription (Max over
// Pro, then the latest expiry), or ErrNotFound when the account has none.
func (p *Postgres) CurrentAppStoreSubscription(ctx context.Context, userID uuid.UUID, now time.Time) (domain.AppStoreSubscription, error) {
	return scanAppStoreSubscription(p.pool.QueryRow(ctx, `SELECT `+appStoreSubscriptionColumns+` FROM app_store_subscriptions
		WHERE user_id=$1 AND revoked_at IS NULL AND expires_at>$2
		ORDER BY CASE plan WHEN 'max' THEN 2 ELSE 1 END DESC, expires_at DESC LIMIT 1`, userID, now.UTC()))
}

// RecordAppStoreNotification logs a processed notification. A redelivery of
// the same notificationUUID is accepted and ignored.
func (p *Postgres) RecordAppStoreNotification(ctx context.Context, x domain.AppStoreNotificationRecord) error {
	if x.NotificationUUID == "" || len(x.NotificationUUID) > 64 || x.NotificationType == "" || x.ReceivedAt.IsZero() {
		return domain.ErrInvalid
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO app_store_notifications(notification_uuid,notification_type,subtype,original_transaction_id,received_at)
		VALUES($1,$2,$3,NULLIF($4,''),$5) ON CONFLICT (notification_uuid) DO NOTHING`,
		x.NotificationUUID, x.NotificationType, x.Subtype, x.OriginalTransactionID, x.ReceivedAt.UTC())
	return storeErr(err)
}
