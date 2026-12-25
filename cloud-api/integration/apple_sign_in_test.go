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

// Environment-gated like the other PostgreSQL tests: it only connects when
// CLOUD_API_TEST_DATABASE_URL passes the 127.0.0.1:15432 safety validation.
func TestAppleSignInStoreLifecycle(t *testing.T) {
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

	hash, err := auth.HashPassword("unusable-" + uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	subject := "001." + uuid.NewString()
	params := domain.AppleSignInParams{Subject: subject, Username: uniqueUsername("apple"), PasswordHash: hash, Now: now}

	// First sign-in without a shared email creates the account and its trial.
	first, err := db.AppleSignIn(ctx, params)
	if err != nil || !first.Created {
		t.Fatalf("first sign-in = %+v, %v", first, err)
	}
	if first.User.Email != "" {
		t.Fatalf("reserved email leaked to the public user: %q", first.User.Email)
	}
	if _, err := db.ActiveEntitlement(ctx, first.User.ID, now.Add(time.Hour)); err != nil {
		t.Fatalf("new apple account has no trial: %v", err)
	}
	var stored string
	if err := raw.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, first.User.ID).Scan(&stored); err != nil || stored != domain.AppleReservedEmail(subject) {
		t.Fatalf("stored email = %q, %v", stored, err)
	}

	// Second sign-in returns the same account and creates nothing.
	params.Username = uniqueUsername("apple")
	params.Now = now.Add(time.Hour)
	second, err := db.AppleSignIn(ctx, params)
	if err != nil || second.Created || second.User.ID != first.User.ID {
		t.Fatalf("second sign-in = %+v, %v", second, err)
	}
	var users int
	if err := raw.QueryRow(ctx, `SELECT count(*) FROM users WHERE username=$1`, params.Username).Scan(&users); err != nil || users != 0 {
		t.Fatalf("returning sign-in created a user: %d %v", users, err)
	}
	var lastLogin time.Time
	if err := raw.QueryRow(ctx, `SELECT last_login_at FROM apple_identities WHERE subject=$1`, subject).Scan(&lastLogin); err != nil || !lastLogin.Equal(params.Now) {
		t.Fatalf("last_login_at = %v, %v", lastLogin, err)
	}

	// A verified Apple email that belongs to a password account is a conflict,
	// never a silent merge, and leaves no partial rows behind.
	existingEmail := integrationEmail()
	if _, _, err := db.Register(ctx, domain.RegisterParams{Username: uniqueUsername("pw"), Email: existingEmail, PasswordHash: hash, Now: now}); err != nil {
		t.Fatalf("register password account: %v", err)
	}
	conflictSubject := "002." + uuid.NewString()
	_, err = db.AppleSignIn(ctx, domain.AppleSignInParams{Subject: conflictSubject, Email: existingEmail, Username: uniqueUsername("apple"), PasswordHash: hash, Now: now})
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("conflict err = %v", err)
	}
	var links int
	if err := raw.QueryRow(ctx, `SELECT count(*) FROM apple_identities WHERE subject=$1`, conflictSubject).Scan(&links); err != nil || links != 0 {
		t.Fatalf("conflict left an identity row: %d %v", links, err)
	}

	// A verified, unused email is kept as the login email and shown.
	emailed := integrationEmail()
	withEmail, err := db.AppleSignIn(ctx, domain.AppleSignInParams{Subject: "003." + uuid.NewString(), Email: emailed, Username: uniqueUsername("apple"), PasswordHash: hash, Now: now})
	if err != nil || !withEmail.Created || withEmail.User.Email != emailed {
		t.Fatalf("emailed sign-in = %+v, %v", withEmail, err)
	}

	// A disabled account cannot sign in with Apple.
	if _, err := raw.Exec(ctx, `UPDATE users SET disabled_at=$2 WHERE id=$1`, first.User.ID, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AppleSignIn(ctx, params); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("disabled sign-in err = %v", err)
	}
}
