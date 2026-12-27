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
	if _, err := db.ApplyAppStoreTransaction(ctx, params(nil, "t3", "com.livetrans.max.monthly", "max", start.Add(3*month), nil, start.Add(2*month))); err != nil {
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
