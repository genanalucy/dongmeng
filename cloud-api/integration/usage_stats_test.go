//go:build integration

package integration_test

import (
	"context"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/dngmeng/cloud-api/internal/migrate"
	"github.com/dngmeng/cloud-api/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Session language pairs are stored only on the caller's own session, come
// back through the paged usage list, and feed the usage statistics window.
func TestUsageStatsStoreLanguagesAndWindow(t *testing.T) {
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

	now := time.Now().UTC().Truncate(time.Microsecond)
	hash, err := auth.HashPassword("usage-stats-password-1")
	if err != nil {
		t.Fatal(err)
	}
	var owner, other uuid.UUID
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = raw.Exec(cleanup, `DELETE FROM users WHERE id=ANY($1)`, []uuid.UUID{owner, other})
	})
	for _, user := range []*uuid.UUID{&owner, &other} {
		if err := raw.QueryRow(ctx, `INSERT INTO users(email,password_hash) VALUES($1,$2) RETURNING id`, integrationEmail(), hash).Scan(user); err != nil {
			t.Fatal("insert user")
		}
	}
	session := func(user uuid.UUID, at time.Time, seconds int, billed bool) uuid.UUID {
		t.Helper()
		// A trial must last exactly three days; a subscription only needs to end after it starts.
		entitlement, id := uuid.New(), uuid.New()
		if _, err := raw.Exec(ctx, `INSERT INTO entitlements(id,user_id,kind,starts_at,expires_at) VALUES($1,$2,'subscription',$3,$4)`, entitlement, user, at.Add(-time.Hour), now.Add(24*time.Hour)); err != nil {
			t.Fatal("insert entitlement")
		}
		if _, err := raw.Exec(ctx, `INSERT INTO translation_sessions(id,user_id,entitlement_id,install_id,jti,expires_at,created_at,ended_at) VALUES($1,$2,$3,$4,$5,$6,$7,$7)`, id, user, entitlement, "usage-stats-"+uuid.NewString(), uuid.New(), now.Add(time.Hour), at); err != nil {
			t.Fatal("insert session")
		}
		if billed {
			if _, err := raw.Exec(ctx, `INSERT INTO usage_records(user_id,session_id,audio_seconds,characters,created_at) VALUES($1,$2,$3,0,$4)`, user, id, seconds, at); err != nil {
				t.Fatal("insert usage")
			}
		}
		return id
	}
	recent := session(owner, now.Add(-time.Hour), 300, true)
	older := session(owner, now.Add(-10*24*time.Hour), 120, true)
	_ = session(owner, now.Add(-2*time.Hour), 0, false) // never billed: not in the statistics
	_ = session(other, now.Add(-time.Hour), 999, true)  // another user's session: never in the owner's statistics

	if _, err := raw.Exec(ctx, `UPDATE translation_sessions SET source_language='zh', target_language='en' WHERE id=$1`, recent); err != nil {
		t.Fatal("set own languages")
	}
	// The pair is written with the session in the same insert.
	{
		entitlement, id := uuid.New(), uuid.New()
		if _, err := raw.Exec(ctx, `INSERT INTO entitlements(id,user_id,kind,starts_at,expires_at) VALUES($1,$2,'subscription',$3,$4)`, entitlement, other, now.Add(-time.Hour), now.Add(24*time.Hour)); err != nil {
			t.Fatal("insert entitlement")
		}
		created := domain.TranslationSession{ID: id, UserID: other, EntitlementID: entitlement, InstallID: "usage-stats-" + uuid.NewString(), JTI: uuid.New(),
			ExpiresAt: now.Add(time.Hour), SourceLanguage: "ja", TargetLanguage: "ko"}
		if err := db.CreateAuthorizedTranslationSessionWithLimit(ctx, created, now, 5); err != nil {
			t.Fatalf("create session with languages: %v", err)
		}
		var source, target string
		if err := raw.QueryRow(ctx, `SELECT source_language,target_language FROM translation_sessions WHERE id=$1`, id).Scan(&source, &target); err != nil || source != "ja" || target != "ko" {
			t.Fatalf("created session languages = %q → %q (%v)", source, target, err)
		}
	}
	if _, err := raw.Exec(ctx, `UPDATE translation_sessions SET source_language='zh', target_language=NULL WHERE id=$1`, older); err == nil {
		t.Fatal("half a language pair was accepted")
	}

	page, err := db.ListAccountUsage(ctx, owner, 50, 0)
	if err != nil || len(page) != 3 {
		t.Fatalf("usage page = %#v, %v", page, err)
	}
	for _, item := range page {
		wantSource, wantTarget := "", ""
		if item.SessionID == recent {
			wantSource, wantTarget = "zh", "en"
		}
		if item.SourceLanguage != wantSource || item.TargetLanguage != wantTarget {
			t.Fatalf("usage item %s languages = %q → %q", item.SessionID, item.SourceLanguage, item.TargetLanguage)
		}
	}

	sessions, err := db.ListUsageStatsSessions(ctx, owner, now.Add(-7*24*time.Hour), now.Add(time.Minute), 100)
	if err != nil || len(sessions) != 1 || sessions[0].AudioSeconds != 300 || sessions[0].SourceLanguage != "zh" || sessions[0].TargetLanguage != "en" {
		t.Fatalf("recent window = %#v, %v", sessions, err)
	}
	sessions, err = db.ListUsageStatsSessions(ctx, owner, now.Add(-30*24*time.Hour), now.Add(-5*24*time.Hour), 100)
	if err != nil || len(sessions) != 1 || sessions[0].AudioSeconds != 120 || sessions[0].SourceLanguage != "" {
		t.Fatalf("older window = %#v, %v", sessions, err)
	}
	sessions, err = db.ListUsageStatsSessions(ctx, owner, now.Add(-30*24*time.Hour), now.Add(time.Minute), 1)
	if err != nil || len(sessions) != 1 || sessions[0].AudioSeconds != 300 {
		t.Fatalf("limited window = %#v, %v", sessions, err)
	}

	// The session list reads the same billed sessions, newest first, with
	// their end time, and can keep only one language pair.
	month := domain.UsageSessionsFilter{Since: now.Add(-30 * 24 * time.Hour), Until: now.Add(time.Minute), Limit: 10}
	listed, err := db.ListUsageSessions(ctx, owner, month)
	if err != nil || len(listed) != 2 || listed[0].SessionID != recent || listed[1].SessionID != older || listed[0].EndedAt == nil || listed[0].AudioSeconds != 300 || listed[0].SourceLanguage != "zh" {
		t.Fatalf("session list = %#v, %v", listed, err)
	}
	month.SourceLanguage, month.TargetLanguage = "zh", "en"
	if listed, err = db.ListUsageSessions(ctx, owner, month); err != nil || len(listed) != 1 || listed[0].SessionID != recent {
		t.Fatalf("zh → en list = %#v, %v", listed, err)
	}
	month.TargetLanguage = "fr"
	if listed, err = db.ListUsageSessions(ctx, owner, month); err != nil || len(listed) != 0 {
		t.Fatalf("zh → fr list = %#v, %v (the other user's zh → fr session must not appear)", listed, err)
	}
	month.SourceLanguage, month.TargetLanguage, month.Limit = "", "", 1
	if listed, err = db.ListUsageSessions(ctx, owner, month); err != nil || len(listed) != 1 || listed[0].SessionID != recent {
		t.Fatalf("limited list = %#v, %v", listed, err)
	}
}
