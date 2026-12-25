//go:build integration

package integration_test

import (
	"context"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/migrate"
	"github.com/dngmeng/cloud-api/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Only families whose every token expired before the cutoff are deleted, as a
// whole; a live family keeps even its long-expired rotated tokens.
func TestPruneDeadRefreshFamilies(t *testing.T) {
	url := isolatedPostgresTestDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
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

	hash, err := auth.HashPassword("refresh-prune-password-1")
	if err != nil {
		t.Fatal(err)
	}
	var owner uuid.UUID
	if err := raw.QueryRow(ctx, `INSERT INTO users(email,password_hash) VALUES($1,$2) RETURNING id`, integrationEmail(), hash).Scan(&owner); err != nil {
		t.Fatal("insert user")
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = raw.Exec(cleanup, `DELETE FROM users WHERE id=$1`, owner)
	})

	now := time.Now().UTC().Truncate(time.Microsecond)
	cutoff := now.Add(-7 * 24 * time.Hour)
	// chain inserts a family of tokens, each created at the given time and
	// living 30 days, each rotated into the next one.
	chain := func(created ...time.Time) uuid.UUID {
		t.Helper()
		family := uuid.New()
		var previous uuid.UUID
		for i, at := range created {
			var id uuid.UUID
			if err := raw.QueryRow(ctx, `INSERT INTO refresh_tokens(user_id,family_id,token_hash,expires_at,created_at) VALUES($1,$2,$3,$4,$5) RETURNING id`,
				owner, family, auth.HashSecret(uuid.NewString()), at.Add(30*24*time.Hour), at).Scan(&id); err != nil {
				t.Fatalf("insert token: %v", err)
			}
			if i > 0 {
				if _, err := raw.Exec(ctx, `UPDATE refresh_tokens SET revoked_at=$2,replaced_by_id=$3 WHERE id=$1`, previous, at, id); err != nil {
					t.Fatalf("rotate: %v", err)
				}
			}
			previous = id
		}
		return family
	}
	day := 24 * time.Hour
	dead := chain(now.Add(-90*day), now.Add(-60*day), now.Add(-40*day)) // last token expired 10 days ago
	live := chain(now.Add(-90*day), now.Add(-day))                      // first token long expired, family still live
	recent := chain(now.Add(-33 * day))                                 // expired 3 days ago: still within the grace

	for {
		deleted, err := db.PruneDeadRefreshFamilies(ctx, cutoff, 1000)
		if err != nil {
			t.Fatalf("prune: %v", err)
		}
		if deleted == 0 {
			break
		}
	}
	count := func(family uuid.UUID) int {
		t.Helper()
		var n int
		if err := raw.QueryRow(ctx, `SELECT count(*) FROM refresh_tokens WHERE family_id=$1`, family).Scan(&n); err != nil {
			t.Fatal("count")
		}
		return n
	}
	if got := count(dead); got != 0 {
		t.Fatalf("dead family kept %d rows", got)
	}
	if got := count(live); got != 2 {
		t.Fatalf("live family has %d rows, want 2", got)
	}
	if got := count(recent); got != 1 {
		t.Fatalf("family inside the grace has %d rows, want 1", got)
	}
}
