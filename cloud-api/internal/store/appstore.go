package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// currentPlanSQL is the plan of subscription a at $2: a renewal that arrived
// early does not change it yet.
const currentPlanSQL = `CASE WHEN a.period_starts_at>$2 THEN COALESCE(a.previous_plan,a.plan) ELSE a.plan END`

// Until such a renewal begins its product does not describe the current plan.
var currentSubscriptionColumns = strings.NewReplacer(
	"product_id,plan", `CASE WHEN a.period_starts_at>$2 AND a.previous_plan<>a.plan THEN '' ELSE a.product_id END,`+currentPlanSQL,
).Replace(appStoreSubscriptionColumns)

func optionalTime(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	value = value.UTC()
	return &value
}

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
//   - Apple renews up to a day early. Until the new period begins the account
//     keeps its previous plan, and an upgrade bought meanwhile replaces it.
//   - A refund of that last transaction revokes the entitlement. A newer
//     purchase restores it, and so does a reversed refund. Of one transaction
//     the copy Apple signed last counts.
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
			// A renewal dated tomorrow belongs to a period that is running.
			starts := purchased
			if starts.After(now) {
				starts = now
			}
			var entitlementID uuid.UUID
			if err := t.QueryRow(ctx, `INSERT INTO entitlements(user_id,kind,starts_at,expires_at) VALUES($1,'subscription',$2,$3) RETURNING id`, owner, starts, expires).Scan(&entitlementID); err != nil {
				return storeErr(err)
			}
			if revoked != nil {
				if _, err := t.Exec(ctx, `UPDATE entitlements SET revoked_at=GREATEST($2::timestamptz,created_at) WHERE id=$1`, entitlementID, *revoked); err != nil {
					return storeErr(err)
				}
			}
			row := t.QueryRow(ctx, `INSERT INTO app_store_subscriptions(original_transaction_id,user_id,entitlement_id,product_id,plan,environment,latest_transaction_id,purchased_at,period_starts_at,expires_at,revoked_at,created_at,updated_at,latest_signed_at)
				VALUES($1,$2,$3,$4,$5,$6,$7,$8,$13,$9,$10,$11,$11,$12) RETURNING `+appStoreSubscriptionColumns,
				x.OriginalTransactionID, owner, entitlementID, x.ProductID, x.Plan, x.Environment, x.TransactionID, starts, expires, revoked, now, optionalTime(x.SignedAt), purchased)
			result, err = scanAppStoreSubscription(row)
			return err
		}

		var latest string
		var boughtAt time.Time
		var signedAt *time.Time
		var currentPlan string
		if err := t.QueryRow(ctx, `SELECT latest_transaction_id,period_starts_at,latest_signed_at,`+currentPlanSQL+` FROM app_store_subscriptions a WHERE original_transaction_id=$1`, x.OriginalTransactionID, now).Scan(&latest, &boughtAt, &signedAt, &currentPlan); err != nil {
			return storeErr(err)
		}
		same := x.TransactionID == latest
		early := boughtAt.After(now) // renewed, but that period has not begun
		stale := false
		switch {
		case same && signedAt != nil && x.SignedAt.Before(*signedAt):
			stale = true
		case same && revoked == nil && existing.RevokedAt == nil:
			// Apple can extend a period that was already paid for.
			stale = !expires.After(existing.ExpiresAt)
		case same:
			// A refund, or one that was reversed.
			if expires.Before(existing.ExpiresAt) {
				expires = existing.ExpiresAt
			}
		case purchased.Before(boughtAt):
			// Only an upgrade bought after an early renewal was made, however
			// late it arrives, comes after it.
			stale = signedAt == nil || !purchased.After(*signedAt) || !expires.After(boughtAt)
		case purchased.Equal(boughtAt):
			stale = expires.Before(existing.ExpiresAt)
		default:
			// The early renewal that such an upgrade replaced.
			stale = !x.SignedAt.IsZero() && x.SignedAt.Before(boughtAt)
		}
		if stale {
			result = existing
			if early && !same && revoked == nil && existing.RevokedAt == nil && expires.After(now) {
				// The running period arrived after its early renewal.
				if _, err := t.Exec(ctx, `UPDATE entitlements SET starts_at=LEAST(starts_at,$2) WHERE id=$1`, existing.EntitlementID, purchased); err != nil {
					return storeErr(err)
				}
				_, err := t.Exec(ctx, `UPDATE app_store_subscriptions SET purchased_at=LEAST(purchased_at,$2),previous_plan=COALESCE(previous_plan,$3) WHERE original_transaction_id=$1`, x.OriginalTransactionID, purchased, x.Plan)
				if err != nil {
					return storeErr(err)
				}
			}
			_, err := t.Exec(ctx, `UPDATE app_store_subscriptions SET updated_at=GREATEST(updated_at,$2),latest_signed_at=CASE WHEN $3 THEN GREATEST(latest_signed_at,$4) ELSE latest_signed_at END WHERE original_transaction_id=$1`, x.OriginalTransactionID, now, same, optionalTime(x.SignedAt))
			return storeErr(err)
		}
		if _, err := t.Exec(ctx, `UPDATE entitlements SET starts_at=LEAST(starts_at,$5), expires_at=$3, revoked_at=CASE WHEN $4::timestamptz IS NULL THEN NULL ELSE GREATEST($4::timestamptz,created_at) END WHERE id=$1 AND user_id=$2`,
			existing.EntitlementID, owner, expires, revoked, purchased); err != nil {
			return storeErr(err)
		}
		// A new transaction starts a billing period at its own purchase date.
		var previousPlan *string
		if !same {
			boughtAt = purchased
			if boughtAt.After(now) && existing.ActiveAt(now) {
				previousPlan = &currentPlan
			}
		}
		row := t.QueryRow(ctx, `UPDATE app_store_subscriptions SET product_id=$2,plan=$3,environment=$4,latest_transaction_id=$5,expires_at=$6,revoked_at=$7,updated_at=GREATEST(updated_at,$8),
			period_starts_at=$9,purchased_at=LEAST(purchased_at,$9),previous_plan=CASE WHEN $10 THEN previous_plan ELSE $11 END,latest_signed_at=$12
			WHERE original_transaction_id=$1 RETURNING `+appStoreSubscriptionColumns,
			x.OriginalTransactionID, x.ProductID, x.Plan, x.Environment, x.TransactionID, expires, revoked, now, boughtAt, same, previousPlan, optionalTime(x.SignedAt))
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
	return scanAppStoreSubscription(p.pool.QueryRow(ctx, `SELECT `+currentSubscriptionColumns+` FROM app_store_subscriptions a
		WHERE user_id=$1 AND revoked_at IS NULL AND expires_at>$2
		ORDER BY CASE `+currentPlanSQL+` WHEN 'max' THEN 2 ELSE 1 END DESC, expires_at DESC LIMIT 1`, userID, now.UTC()))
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
