//go:build integration

package integration_test

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/dngmeng/cloud-api/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestAStatementBehindAStuckLockGivesUp(t *testing.T) {
	f := newSignInFixture(t)
	user := f.user(uniqueUsername("stuck"))
	db, err := store.Open(f.ctx, os.Getenv("CLOUD_API_TEST_DATABASE_URL")+"&statement_timeout=300")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	stuck, err := f.raw.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stuck.Rollback(f.ctx) }()
	if _, err := stuck.Exec(f.ctx, `LOCK TABLE feedback_messages IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	message := domain.FeedbackMessage{ID: uuid.New(), UserID: user, Message: "x", CreatedAt: f.now}
	var failure *pgconn.PgError
	if err := db.CreateFeedbackMessage(f.ctx, message); !errors.As(err, &failure) || failure.Code != "57014" {
		t.Fatalf("behind the lock = %v", err)
	}
	if err := stuck.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateFeedbackMessage(f.ctx, message); err != nil {
		t.Fatalf("after the lock = %v", err)
	}
}

// Another server's clock may be a little ahead of the one that ends a session.
func TestSessionsEndDespiteAClockBehindTheirCreation(t *testing.T) {
	f := newSignInFixture(t)
	user := f.user(uniqueUsername("skew"))
	var entitlement uuid.UUID
	if err := f.raw.QueryRow(f.ctx, `INSERT INTO entitlements(user_id,kind,starts_at,expires_at) VALUES($1,'trial',$2,$3) RETURNING id`, user, f.now.Add(-time.Hour), f.now.Add(71*time.Hour)).Scan(&entitlement); err != nil {
		t.Fatal(err)
	}
	create := func(at time.Time) (uuid.UUID, error) {
		id := uuid.New()
		return id, f.db.CreateAuthorizedTranslationSessionWithLimit(f.ctx, domain.TranslationSession{ID: id, UserID: user, EntitlementID: entitlement, InstallID: "skew", JTI: uuid.New(), ExpiresAt: at.Add(5 * time.Minute)}, at, 1)
	}
	first, err := create(f.now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	second, err := create(f.now)
	if err != nil {
		t.Fatalf("replacing a session from a clock ahead = %v", err)
	}
	if err := f.db.EndTranslationSession(f.ctx, user, second, f.now.Add(-time.Second)); err != nil {
		t.Fatalf("ending = %v", err)
	}
	var open int
	if err := f.raw.QueryRow(f.ctx, `SELECT count(*) FROM translation_sessions WHERE id IN ($1,$2) AND ended_at IS NULL`, first, second).Scan(&open); err != nil || open != 0 {
		t.Fatalf("still open = %d, %v", open, err)
	}
}
