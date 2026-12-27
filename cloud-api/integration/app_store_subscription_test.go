//go:build integration

package integration_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/dngmeng/cloud-api/internal/migrate"
	"github.com/dngmeng/cloud-api/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Environment-gated like the other PostgreSQL tests.
func TestAppStoreSubscriptionStoreLifecycle(t *testing.T) {
	url := isolatedPostgresTestDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := migrate.Run(ctx, migrate.Config{DatabaseURL: url, Directory: repositoryMigrationDirectory(t), Schema: "public"}); err != nil {
		t.Fatal("apply migrations")
	}
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal("open store")
	}
	t.Cleanup(db.Close)
	raw, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal("open fixture pool")
	}
	t.Cleanup(raw.Close)

	hash, err := auth.HashPassword("subscription-" + uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	owner, trial, err := db.Register(ctx, domain.RegisterParams{Username: uniqueUsername("sub"), Email: integrationEmail(), PasswordHash: hash, Now: start})
	if err != nil {
		t.Fatalf("register owner: %v", err)
	}
	other, _, err := db.Register(ctx, domain.RegisterParams{Username: uniqueUsername("sub"), Email: integrationEmail(), PasswordHash: hash, Now: start})
	if err != nil {
		t.Fatalf("register other: %v", err)
	}
	original := "orig-" + uuid.NewString()[:8]
	month := 30 * 24 * time.Hour
	params := func(user *uuid.UUID, tx string, product, plan string, expires time.Time, revoked *time.Time, now time.Time) domain.ApplyAppStoreTransactionParams {
		token := owner.ID
		return domain.ApplyAppStoreTransactionParams{UserID: user, AppAccountToken: &token, TransactionID: tx, OriginalTransactionID: original,
			ProductID: product, Plan: plan, Environment: "Sandbox", PurchasedAt: start, ExpiresAt: expires, RevokedAt: revoked, Now: now}
	}
	ownerID := owner.ID

	// Purchase: subscription entitlement outranks the trial by expiry.
	sub, err := db.ApplyAppStoreTransaction(ctx, params(&ownerID, "t1", "com.livetrans.pro.monthly", "pro", start.Add(month), nil, start))
	if err != nil || sub.Plan != "pro" || sub.UserID != ownerID {
		t.Fatalf("purchase = %+v, %v", sub, err)
	}
	active, err := db.ActiveEntitlement(ctx, ownerID, start.Add(10*24*time.Hour))
	if err != nil || active.Kind != "subscription" || !active.ExpiresAt.Equal(start.Add(month)) || !active.Valid() {
		t.Fatalf("active after purchase = %+v, %v (trial %v)", active, err, trial.ID)
	}

	// Another account cannot claim the same subscription.
	otherID := other.ID
	if _, err := db.ApplyAppStoreTransaction(ctx, params(&otherID, "t1", "com.livetrans.pro.monthly", "pro", start.Add(month), nil, start)); !errors.Is(err, domain.ErrConflict) && !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("other account err = %v", err)
	}

	// Renewal via server notification (no user) upgrades to Max and extends.
	overview, err := db.AccountOverview(ctx, ownerID, time.Now())
	if err != nil || overview.Entitlement == nil || overview.Entitlement.Kind != "subscription" || !overview.PeriodStartsAt.Equal(start) {
		t.Fatalf("overview period before renewal = %+v, %v", overview, err)
	}
	renewal := params(nil, "t2", "com.livetrans.max.monthly", "max", start.Add(2*month), nil, start.Add(month))
	renewal.PurchasedAt = start.Add(month)
	renewed, err := db.ApplyAppStoreTransaction(ctx, renewal)
	if err != nil || renewed.Plan != "max" || !renewed.ExpiresAt.Equal(start.Add(2*month)) {
		t.Fatalf("renewal = %+v, %v", renewed, err)
	}
	// The renewal starts the current period; the entitlement keeps its start.
	overview, err = db.AccountOverview(ctx, ownerID, time.Now())
	if err != nil || !overview.PeriodStartsAt.Equal(start.Add(month)) || !overview.Entitlement.StartsAt.Equal(start) {
		t.Fatalf("overview period after renewal = %+v, %v", overview, err)
	}
	// A stale, out-of-order transaction never shortens it.
	stale, err := db.ApplyAppStoreTransaction(ctx, params(nil, "t1", "com.livetrans.pro.monthly", "pro", start.Add(month), nil, start.Add(month)))
	if err != nil || stale.Plan != "max" || !stale.ExpiresAt.Equal(start.Add(2*month)) {
		t.Fatalf("stale = %+v, %v", stale, err)
	}
	if overview, err := db.AccountOverview(ctx, ownerID, time.Now()); err != nil || !overview.PeriodStartsAt.Equal(start.Add(month)) {
		t.Fatalf("stale transaction moved the period = %+v, %v", overview, err)
	}
	current, err := db.CurrentAppStoreSubscription(ctx, ownerID, start.Add(month+time.Hour))
	if err != nil || current.Plan != "max" {
		t.Fatalf("current = %+v, %v", current, err)
	}

	// Refund revokes access; the account falls back to no subscription.
	refundAt := start.Add(month + 24*time.Hour)
	if _, err := db.ApplyAppStoreTransaction(ctx, params(nil, "t2", "com.livetrans.max.monthly", "max", start.Add(2*month), &refundAt, refundAt)); err != nil {
		t.Fatalf("refund: %v", err)
	}
	if _, err := db.CurrentAppStoreSubscription(ctx, ownerID, refundAt.Add(time.Hour)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("current after refund err = %v", err)
	}
	if _, err := db.ActiveEntitlement(ctx, ownerID, refundAt.Add(time.Hour)); !errors.Is(err, domain.ErrNoEntitlement) {
		t.Fatalf("entitlement after refund err = %v", err)
	}
	// A newer renewal after the refund restores access.
	again := params(nil, "t3", "com.livetrans.max.monthly", "max", start.Add(3*month), nil, start.Add(2*month))
	again.PurchasedAt = start.Add(2 * month)
	if _, err := db.ApplyAppStoreTransaction(ctx, again); err != nil {
		t.Fatalf("re-subscribe: %v", err)
	}
	if active, err := db.ActiveEntitlement(ctx, ownerID, start.Add(2*month+time.Hour)); err != nil || active.Kind != "subscription" {
		t.Fatalf("entitlement after re-subscribe = %+v, %v", active, err)
	}

	// A notification for a subscription nobody bound, whose token names no
	// account, is not found; one whose token names an account binds to it.
	ghost := uuid.New()
	unknown := domain.ApplyAppStoreTransactionParams{AppAccountToken: &ghost, TransactionID: "g1", OriginalTransactionID: "ghost-" + uuid.NewString()[:8],
		ProductID: "com.livetrans.pro.monthly", Plan: "pro", Environment: "Sandbox", PurchasedAt: start, ExpiresAt: start.Add(month), Now: start}
	if _, err := db.ApplyAppStoreTransaction(ctx, unknown); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown notification err = %v", err)
	}
	unknown.AppAccountToken = &otherID
	bound, err := db.ApplyAppStoreTransaction(ctx, unknown)
	if err != nil || bound.UserID != otherID {
		t.Fatalf("token-bound notification = %+v, %v", bound, err)
	}

	// Notifications are logged once; redelivery is accepted.
	record := domain.AppStoreNotificationRecord{NotificationUUID: uuid.NewString(), NotificationType: "DID_RENEW", OriginalTransactionID: original, ReceivedAt: start}
	for i := 0; i < 2; i++ {
		if err := db.RecordAppStoreNotification(ctx, record); err != nil {
			t.Fatalf("record notification #%d: %v", i, err)
		}
	}
	var logged int
	if err := raw.QueryRow(ctx, `SELECT count(*) FROM app_store_notifications WHERE notification_uuid=$1`, record.NotificationUUID).Scan(&logged); err != nil || logged != 1 {
		t.Fatalf("logged = %d, %v", logged, err)
	}
}

// The purchase made last decides, whatever order the news arrives in.
func TestAppStoreSubscriptionFollowsTheLastPurchase(t *testing.T) {
	f := newSignInFixture(t)
	registered, _, err := f.db.Register(f.ctx, domain.RegisterParams{Username: uniqueUsername("last"), Email: integrationEmail(), PasswordHash: f.hash, Now: f.now})
	if err != nil {
		t.Fatal(err)
	}
	user := registered.ID
	day := 24 * time.Hour
	start := f.now.Add(-60 * day).Truncate(time.Second)
	type step struct {
		tx, plan        string
		bought, expires int // days after start
		refunded        int // 0: not refunded
		signed          int
	}
	run := func(t *testing.T, steps ...step) domain.AppStoreSubscription {
		t.Helper()
		var got domain.AppStoreSubscription
		original := "orig-" + uuid.NewString()[:8]
		for _, s := range steps {
			x := domain.ApplyAppStoreTransactionParams{UserID: &user, TransactionID: s.tx, OriginalTransactionID: original, ProductID: "com.livetrans." + s.plan, Plan: s.plan, Environment: "Sandbox",
				PurchasedAt: start.Add(time.Duration(s.bought) * day), ExpiresAt: start.Add(time.Duration(s.expires) * day), SignedAt: start.Add(time.Duration(s.signed) * day), Now: f.now}
			if s.refunded > 0 {
				at := start.Add(time.Duration(s.refunded) * day)
				x.RevokedAt = &at
			}
			var err error
			if got, err = f.db.ApplyAppStoreTransaction(f.ctx, x); err != nil {
				t.Fatalf("%+v: %v", s, err)
			}
		}
		var expires time.Time
		var revoked bool
		if err := f.raw.QueryRow(f.ctx, `SELECT expires_at,revoked_at IS NOT NULL FROM entitlements WHERE id=$1`, got.EntitlementID).Scan(&expires, &revoked); err != nil {
			t.Fatal(err)
		}
		if !expires.Equal(got.ExpiresAt) || revoked != (got.RevokedAt != nil) {
			t.Fatalf("entitlement (%v, revoked %v) differs from subscription %+v", expires, revoked, got)
		}
		return got
	}
	for _, test := range []struct {
		name    string
		steps   []step
		plan    string
		expires int
		revoked bool
	}{
		{"yearly pro to monthly max", []step{{"a", "pro", 0, 365, 0, 0}, {"b", "max", 40, 70, 0, 40}}, "max", 70, false},
		{"and the old one arrives again", []step{{"a", "pro", 0, 365, 0, 0}, {"b", "max", 40, 70, 0, 40}, {"a", "pro", 0, 365, 0, 0}}, "max", 70, false},
		{"and the old one is refunded in part", []step{{"a", "pro", 0, 365, 0, 0}, {"b", "max", 40, 70, 0, 40}, {"a", "pro", 0, 365, 41, 41}}, "max", 70, false},
		{"last month is refunded", []step{{"a", "pro", 30, 60, 0, 30}, {"b", "pro", 60, 90, 0, 60}, {"a", "pro", 30, 60, 61, 61}}, "pro", 90, false},
		{"this month is refunded", []step{{"a", "pro", 30, 60, 0, 30}, {"b", "pro", 60, 90, 0, 60}, {"b", "pro", 60, 90, 61, 61}}, "pro", 90, true},
		{"an old copy after the refund", []step{{"a", "pro", 60, 90, 0, 60}, {"a", "pro", 60, 90, 61, 61}, {"a", "pro", 60, 90, 0, 60}}, "pro", 90, true},
		{"the refund is reversed", []step{{"a", "pro", 60, 90, 0, 60}, {"a", "pro", 60, 90, 61, 61}, {"a", "pro", 60, 90, 0, 62}}, "pro", 90, false},
		{"bought again after a refund", []step{{"a", "pro", 60, 90, 0, 60}, {"a", "pro", 60, 90, 61, 61}, {"b", "pro", 62, 92, 0, 62}}, "pro", 92, false},
		{"Apple extends the period", []step{{"a", "pro", 60, 90, 0, 60}, {"a", "pro", 60, 97, 0, 65}}, "pro", 97, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := run(t, test.steps...)
			if got.Plan != test.plan || !got.ExpiresAt.Equal(start.Add(time.Duration(test.expires)*day)) || (got.RevokedAt != nil) != test.revoked {
				t.Fatalf("got %+v", got)
			}
		})
	}

	// Apple renews up to a day early: day 61 is tomorrow.
	for _, test := range []struct {
		name    string
		steps   []step
		plan    string // today
		expires int
		starts  int
	}{
		{"downgrade renewed early", []step{{"a", "max", 31, 61, 0, 31}, {"b", "pro", 61, 91, 0, 60}}, "max", 91, 31},
		{"and sent again", []step{{"a", "max", 31, 61, 0, 31}, {"b", "pro", 61, 91, 0, 60}, {"b", "pro", 61, 91, 0, 60}}, "max", 91, 31},
		{"the renewal comes first", []step{{"b", "pro", 61, 91, 0, 60}, {"a", "max", 31, 61, 0, 31}}, "max", 91, 31},
		{"upgrade after an early renewal", []step{{"a", "pro", 31, 61, 0, 31}, {"b", "pro", 61, 91, 0, 59}, {"c", "max", 60, 425, 0, 60}}, "max", 425, 31},
		{"and the replaced renewal again", []step{{"a", "pro", 31, 61, 0, 31}, {"b", "pro", 61, 91, 0, 59}, {"c", "max", 60, 425, 0, 60}, {"b", "pro", 61, 91, 0, 59}}, "max", 425, 31},
		{"the upgrade arrives late", []step{{"a", "pro", 29, 59, 0, 29}, {"b", "pro", 59, 89, 0, 57}, {"c", "max", 58, 423, 0, 58}}, "max", 423, 29},
		{"only the renewal known, then an upgrade", []step{{"b", "pro", 61, 91, 0, 59}, {"c", "max", 60, 425, 0, 60}}, "max", 425, 60},
		{"only the renewal known", []step{{"b", "pro", 61, 91, 0, 60}}, "pro", 91, 60},
		{"an old yearly copy during an early renewal", []step{{"y", "pro", 0, 365, 0, 0}, {"a", "max", 31, 61, 0, 31}, {"b", "max", 61, 91, 0, 60}, {"y", "pro", 0, 365, 0, 0}}, "max", 91, 0},
		{"a refund of it", []step{{"y", "pro", 0, 365, 0, 0}, {"a", "max", 31, 61, 0, 31}, {"b", "max", 61, 91, 0, 60}, {"y", "pro", 0, 365, 60, 60}}, "max", 91, 0},
		{"the running period sent again", []step{{"a", "max", 31, 61, 0, 31}, {"b", "pro", 61, 91, 0, 60}, {"a", "max", 31, 61, 0, 31}}, "max", 91, 31},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := f.raw.Exec(f.ctx, `DELETE FROM app_store_subscriptions WHERE user_id=$1`, user); err != nil {
				t.Fatal(err)
			}
			if _, err := f.raw.Exec(f.ctx, `DELETE FROM entitlements WHERE user_id=$1 AND kind='subscription'`, user); err != nil {
				t.Fatal(err)
			}
			got := run(t, test.steps...)
			current, err := f.db.CurrentAppStoreSubscription(f.ctx, user, f.now)
			if err != nil || current.Plan != test.plan {
				t.Fatalf("plan shown = %q, %v", current.Plan, err)
			}
			if test.name == "downgrade renewed early" && current.ProductID != "" {
				t.Fatalf("product shown = %q", current.ProductID)
			}
			if quota, err := f.db.QuotaEntitlement(f.ctx, user, f.now); err != nil || quota.Plan != test.plan {
				t.Fatalf("plan counted = %q, %v", quota.Plan, err)
			}
			entitlement, err := f.db.ActiveEntitlement(f.ctx, user, f.now)
			if err != nil || !entitlement.StartsAt.Equal(start.Add(time.Duration(test.starts)*day)) || !got.ExpiresAt.Equal(start.Add(time.Duration(test.expires)*day)) {
				t.Fatalf("active = %+v, subscription = %+v, %v", entitlement, got, err)
			}
			if overview, err := f.db.AccountOverview(f.ctx, user, f.now); err != nil || overview.PeriodStartsAt.After(f.now) {
				t.Fatalf("period = %+v, %v", overview, err)
			}
		})
	}
	// A late copy of the refund does not undo its reversal.
	if got := run(t, step{"a", "pro", 60, 90, 0, 60}, step{"a", "pro", 60, 90, 61, 61}, step{"a", "pro", 60, 90, 0, 62}, step{"a", "pro", 60, 90, 61, 61}); got.RevokedAt != nil {
		t.Fatalf("got %+v", got)
	}

	// An administrator's decision stands when the app sends the purchase again.
	got := run(t, step{"a", "pro", 60, 90, 0, 60})
	if _, err := f.raw.Exec(f.ctx, `UPDATE entitlements SET revoked_at=GREATEST(now(),created_at) WHERE id=$1`, got.EntitlementID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ApplyAppStoreTransaction(f.ctx, domain.ApplyAppStoreTransactionParams{UserID: &user, TransactionID: "a", OriginalTransactionID: got.OriginalTransactionID, ProductID: "com.livetrans.pro", Plan: "pro", Environment: "Sandbox",
		PurchasedAt: start.Add(60 * day), ExpiresAt: start.Add(90 * day), SignedAt: start.Add(60 * day), Now: f.now}); err != nil {
		t.Fatal(err)
	}
	var revoked bool
	if err := f.raw.QueryRow(f.ctx, `SELECT revoked_at IS NOT NULL FROM entitlements WHERE id=$1`, got.EntitlementID).Scan(&revoked); err != nil || !revoked {
		t.Fatalf("revoked = %v, %v", revoked, err)
	}
}
