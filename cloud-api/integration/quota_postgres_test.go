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

// TestUsageQuotaPersistence covers the SQL behind monthly allowances and the
// disabled/deleted account checks against isolated PostgreSQL.
func TestUsageQuotaPersistence(t *testing.T) {
	dsn := isolatedPostgresTestDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := migrate.Run(ctx, migrate.Config{DatabaseURL: dsn, Directory: repositoryMigrationDirectory(t), Schema: "public"}); err != nil {
		t.Fatal("apply quota test migrations")
	}
	db, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal("open isolated quota test database")
	}
	t.Cleanup(db.Close)
	raw, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("open quota fixture pool")
	}
	t.Cleanup(raw.Close)
	owner, other := insertHistoryUser(t, ctx, raw, "quota-owner"), insertHistoryUser(t, ctx, raw, "quota-other")
	users := []uuid.UUID{owner, other}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, statement := range []string{`DELETE FROM usage_records WHERE user_id=ANY($1)`, `DELETE FROM translation_sessions WHERE user_id=ANY($1)`, `DELETE FROM refresh_tokens WHERE user_id=ANY($1)`, `DELETE FROM entitlements WHERE user_id=ANY($1)`, `DELETE FROM users WHERE id=ANY($1)`} {
			if _, err := raw.Exec(cleanup, statement, users); err != nil {
				t.Error("cleanup quota fixtures")
			}
		}
	})
	now := time.Now().UTC().Truncate(time.Microsecond)

	if _, err := db.QuotaEntitlement(ctx, owner, now); !errors.Is(err, domain.ErrNoEntitlement) {
		t.Fatalf("no plan = %v", err)
	}
	addPlan := func(user uuid.UUID, kind string, start time.Time) uuid.UUID {
		t.Helper()
		days := 365
		if kind == "trial" {
			days = 3
		}
		id := uuid.New()
		if _, err := raw.Exec(ctx, `INSERT INTO entitlements(id,user_id,kind,starts_at,expires_at) VALUES($1,$2,$3,$4,$5)`, id, user, kind, start, start.Add(time.Duration(days)*24*time.Hour)); err != nil {
			t.Fatalf("insert %s: %v", kind, err)
		}
		return id
	}
	trial := addPlan(owner, "trial", now.Add(-time.Hour))
	if plan, err := db.QuotaEntitlement(ctx, owner, now); err != nil || plan.Plan != "trial" || !plan.StartsAt.Equal(now.Add(-time.Hour)) {
		t.Fatalf("trial = %+v, %v", plan, err)
	}
	addPlan(owner, "package", now.Add(-2*time.Hour))
	if plan, err := db.QuotaEntitlement(ctx, owner, now); err != nil || plan.Plan != "package" {
		t.Fatalf("the package outranks the trial: %+v, %v", plan, err)
	}

	addSession := func(user, entitlement uuid.UUID, at time.Time) (uuid.UUID, uuid.UUID) {
		t.Helper()
		session, jti := uuid.New(), uuid.New()
		if _, err := raw.Exec(ctx, `INSERT INTO translation_sessions(id,user_id,entitlement_id,install_id,jti,expires_at,created_at,ended_at) VALUES($1,$2,$3,$4,$5,$6,$7,$7)`, session, user, entitlement, "quota-"+uuid.NewString(), jti, at.Add(5*time.Minute), at); err != nil {
			t.Fatalf("insert session: %v", err)
		}
		return session, jti
	}
	report := func(session uuid.UUID, seconds int) {
		t.Helper()
		if _, err := raw.Exec(ctx, `INSERT INTO usage_records(user_id,session_id,audio_seconds,characters,created_at) SELECT user_id,id,$2,0,created_at FROM translation_sessions WHERE id=$1`, session, seconds); err != nil {
			t.Fatalf("insert usage: %v", err)
		}
	}
	// Metered: two connections, one reported twice and once late with less.
	metered, jti := addSession(owner, trial, now.Add(-30*time.Minute))
	report(metered, 999)
	first, second := uuid.New(), uuid.New()
	for _, step := range []struct {
		connection uuid.UUID
		seconds    int
	}{{first, 10}, {first, 25}, {first, 20}, {second, 7}} {
		if err := db.RecordSessionAudio(ctx, owner, metered, jti, step.connection, step.seconds, now); err != nil {
			t.Fatalf("record %+v: %v", step, err)
		}
	}
	for name, attempt := range map[string][3]uuid.UUID{"other user": {other, metered, jti}, "wrong token id": {owner, metered, uuid.New()}, "unknown session": {owner, uuid.New(), jti}} {
		if err := db.RecordSessionAudio(ctx, attempt[0], attempt[1], attempt[2], uuid.New(), 100, now); !errors.Is(err, domain.ErrUnauthorized) {
			t.Errorf("%s = %v", name, err)
		}
	}
	// Reported by the client only, outside the window, and someone else's.
	fallback, _ := addSession(owner, trial, now.Add(-20*time.Minute))
	report(fallback, 5)
	outside, _ := addSession(owner, trial, now.Add(-50*time.Minute))
	report(outside, 500)
	otherSession, _ := addSession(other, addPlan(other, "trial", now.Add(-time.Hour)), now.Add(-10*time.Minute))
	report(otherSession, 700)
	addSession(owner, trial, now.Add(-15*time.Minute))
	if seconds, err := db.SpeechSeconds(ctx, owner, now.Add(-40*time.Minute), now); err != nil || seconds != 25+7+5 {
		t.Fatalf("SpeechSeconds() = %d, %v, want 37", seconds, err)
	}

	// The statistics count the same seconds, with or without the client's
	// report, and leave out the session nobody used.
	unreported, unreportedJTI := addSession(owner, trial, now.Add(-12*time.Minute))
	if err := db.RecordSessionAudio(ctx, owner, unreported, unreportedJTI, uuid.New(), 60, now); err != nil {
		t.Fatalf("record unreported session: %v", err)
	}
	allowance, err := db.SpeechSeconds(ctx, owner, now.Add(-40*time.Minute), now)
	if err != nil || allowance != 97 {
		t.Fatalf("SpeechSeconds() = %d, %v, want 97", allowance, err)
	}
	stats, err := db.ListUsageStatsSessions(ctx, owner, now.Add(-40*time.Minute), now, 10)
	if err != nil || len(stats) != 3 || int64(stats[0].AudioSeconds+stats[1].AudioSeconds+stats[2].AudioSeconds) != allowance {
		t.Fatalf("stats sessions = %+v, %v", stats, err)
	}
	listed, err := db.ListUsageSessions(ctx, owner, domain.UsageSessionsFilter{Since: now.Add(-40 * time.Minute), Until: now, Limit: 10})
	if err != nil || len(listed) != 3 || listed[0].SessionID != unreported || listed[0].AudioSeconds != 60 || listed[2].SessionID != metered || listed[2].AudioSeconds != 32 {
		t.Fatalf("session list = %+v, %v", listed, err)
	}
	overview, err := db.AccountOverview(ctx, owner, now)
	if err != nil || int64(overview.Usage.AudioSeconds) != allowance+500 || overview.Usage.SessionCount != 4 || overview.Usage.LastUsedAt == nil || !overview.Usage.LastUsedAt.Equal(now) {
		t.Fatalf("overview usage = %+v, %v", overview.Usage, err)
	}
	if page, err := db.ListAccountUsage(ctx, owner, 10, 0); err != nil || len(page) != 5 || page[0].DurationSeconds != 60 || page[1].DurationSeconds != 0 {
		t.Fatalf("usage page = %+v, %v", page, err)
	}

	// Extending keeps a running session alive up to the end of its plan and
	// never revives one that is over.
	expiry := func(session uuid.UUID) time.Time {
		t.Helper()
		var at time.Time
		if err := raw.QueryRow(ctx, `SELECT expires_at FROM translation_sessions WHERE id=$1`, session).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at.UTC()
	}
	running, runningJTI := addSession(owner, trial, now.Add(-time.Minute))
	if _, err := raw.Exec(ctx, `UPDATE translation_sessions SET ended_at=NULL WHERE id=ANY($1)`, []uuid.UUID{running, fallback}); err != nil {
		t.Fatal(err)
	}
	extend := func(user, session, jti uuid.UUID, until time.Time) time.Time {
		t.Helper()
		if err := db.ExtendTranslationSession(ctx, user, session, jti, until, now); err != nil {
			t.Fatal(err)
		}
		return expiry(session)
	}
	original, planEnd := expiry(running), now.Add(-time.Hour).Add(72*time.Hour)
	if at := extend(other, running, runningJTI, now.Add(time.Hour)); !at.Equal(original) {
		t.Fatalf("another user extended the session to %v", at)
	}
	if at := extend(owner, running, uuid.New(), now.Add(time.Hour)); !at.Equal(original) {
		t.Fatalf("a wrong token extended the session to %v", at)
	}
	if at := extend(owner, running, runningJTI, now.Add(time.Hour)); !at.Equal(now.Add(time.Hour)) {
		t.Fatalf("extended to %v", at)
	}
	if at := extend(owner, running, runningJTI, now.Add(time.Minute)); !at.Equal(now.Add(time.Hour)) {
		t.Fatalf("shortened to %v", at)
	}
	if at := extend(owner, running, runningJTI, now.Add(1000*time.Hour)); !at.Equal(planEnd) {
		t.Fatalf("extended past the plan to %v", at)
	}
	var fallbackJTI uuid.UUID
	if err := raw.QueryRow(ctx, `SELECT jti FROM translation_sessions WHERE id=$1`, fallback).Scan(&fallbackJTI); err != nil {
		t.Fatal(err)
	}
	for name, dead := range map[string][2]uuid.UUID{"expired": {fallback, fallbackJTI}, "ended": {unreported, unreportedJTI}} {
		before := expiry(dead[0])
		if at := extend(owner, dead[0], dead[1], now.Add(time.Hour)); !at.Equal(before) {
			t.Fatalf("%s session was revived until %v", name, at)
		}
	}

	// The whole path: one five-minute token, checked every second, translates
	// for 40 minutes and stops within one TTL once the checks stop.
	service := auth.AuthorizationService{Store: db, MaxConcurrentSessions: auth.TwoActiveTranslationSessionLimit, Tokens: auth.TokenIssuer{Issuer: "it-cloud", Audience: "it-api", SessionAudience: "it-agent", AccessSecret: []byte("integration-access-secret-0123456789"), SessionSecret: []byte("integration-session-secret-0123456789")}}
	grant, err := service.CreateTranslationSession(ctx, owner, "quota-long", now)
	if err != nil {
		t.Fatal(err)
	}
	at := now
	for ; at.Before(now.Add(40 * time.Minute)); at = at.Add(time.Second) {
		if _, err := service.AuthorizeTranslationSession(ctx, grant.Token, at); err != nil {
			t.Fatalf("after %v: %v", at.Sub(now), err)
		}
	}
	connection := uuid.New()
	if err := service.RecordSessionAudio(ctx, grant.Token, connection, 2400, at); err != nil {
		t.Fatalf("record audio with the expired token: %v", err)
	}
	var stopped domain.TerminatedTranslationSessionError
	if _, err := service.AuthorizeTranslationSession(ctx, grant.Token, at.Add(auth.DefaultTranslationSessionTTL)); !errors.As(err, &stopped) || stopped.Reason != domain.TerminationExpired {
		t.Fatalf("after the checks stopped = %v", err)
	}

	// A disabled account keeps its refresh token and hears why; a deleted one
	// is simply unauthorized.
	hash := []byte("quota-refresh-hash-0123456789abc")
	if _, err := db.CreateRefreshToken(ctx, domain.CreateRefreshParams{UserID: owner, FamilyID: uuid.New(), Hash: hash, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatalf("create refresh token: %v", err)
	}
	rotate := func() error {
		_, _, err := db.RotateRefreshToken(ctx, hash, []byte("quota-refresh-next-0123456789abc"), now, now.Add(time.Hour))
		return err
	}
	if _, err := raw.Exec(ctx, `UPDATE users SET disabled_at=$2 WHERE id=$1`, owner, now); err != nil {
		t.Fatal("disable user")
	}
	if state, err := db.UserAuthState(ctx, owner); err != nil || state.Enabled || state.Deleted {
		t.Fatalf("disabled state = %+v, %v", state, err)
	}
	if err := rotate(); !errors.Is(err, domain.ErrAccountDisabled) {
		t.Fatalf("disabled refresh = %v", err)
	}
	if _, err := raw.Exec(ctx, `UPDATE users SET disabled_at=NULL WHERE id=$1`, owner); err != nil {
		t.Fatal("enable user")
	}
	if err := rotate(); err != nil {
		t.Fatalf("refresh after the account was enabled again = %v", err)
	}
}
