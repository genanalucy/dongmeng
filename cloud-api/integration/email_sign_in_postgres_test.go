//go:build integration

package integration_test

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/dngmeng/cloud-api/internal/migrate"
	"github.com/dngmeng/cloud-api/internal/store"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type noMail struct{}

func (noMail) SendSignInCode(context.Context, string, string) error { return nil }

type signInFixture struct {
	t       *testing.T
	ctx     context.Context
	db      *store.Postgres
	raw     *pgxpool.Pool
	service *auth.EmailSignInService
	hash    string
	now     time.Time
}

func newSignInFixture(t *testing.T) *signInFixture {
	t.Helper()
	url := isolatedPostgresTestDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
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
	service, err := auth.NewEmailSignInService(auth.EmailSignInService{Secret: []byte(uuid.NewString()), Sender: noMail{}})
	if err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword("Correct1")
	if err != nil {
		t.Fatal(err)
	}
	// deleted_at must not precede created_at, which the database sets itself.
	return &signInFixture{t: t, ctx: ctx, db: db, raw: raw, service: service, hash: hash, now: time.Now().UTC().Truncate(time.Second).Add(time.Minute)}
}

// code stores a new code for email at the fixture's time and returns it.
func (f *signInFixture) code(email string) string {
	f.t.Helper()
	code, params, err := f.service.Issue(domain.Email(email), netip.MustParseAddr("203.0.113.7"), f.now)
	if err != nil {
		f.t.Fatal(err)
	}
	params.IPRateLimitKey = randomHash()
	if err := f.db.CreateEmailSignInCode(f.ctx, params); err != nil {
		f.t.Fatalf("create code: %v", err)
	}
	return code
}

func (f *signInFixture) signIn(email, code, password string) (domain.EmailSignInResult, error) {
	return f.db.EmailSignIn(f.ctx, domain.EmailSignInParams{Email: email, Code: code, CodePepper: f.service.Secret, Password: password, Username: uniqueUsername("user"), Now: f.now})
}

func otherCode(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func TestEmailSignInStoreLifecycle(t *testing.T) {
	f := newSignInFixture(t)
	email := integrationEmail()

	// A new address gets an account, its trial and a verified address.
	code := f.code(email)
	if _, err := f.signIn(email, otherCode(code), ""); !errors.Is(err, domain.ErrEmailCodeInvalid) {
		t.Fatalf("wrong code err = %v", err)
	}
	first, err := f.signIn(email, code, "")
	if err != nil || !first.Created || first.User.Email != email {
		t.Fatalf("first sign-in = %+v, %v", first, err)
	}
	if _, err := f.db.ActiveEntitlement(f.ctx, first.User.ID, f.now.Add(time.Hour)); err != nil {
		t.Fatalf("no trial: %v", err)
	}
	if profile, err := f.db.AccountIdentity(f.ctx, first.User.ID); err != nil || !profile.EmailVerified || profile.AppleLinked {
		t.Fatalf("profile = %+v, %v", profile, err)
	}
	// A code works once.
	if _, err := f.signIn(email, code, ""); !errors.Is(err, domain.ErrEmailCodeInvalid) {
		t.Fatalf("reused code err = %v", err)
	}
	// The same address comes back to the same account.
	f.now = f.now.Add(2 * time.Minute)
	second, err := f.signIn(email, f.code(email), "")
	if err != nil || second.Created || second.User.ID != first.User.ID {
		t.Fatalf("second sign-in = %+v, %v", second, err)
	}

	// Five wrong attempts end a code, and each one is committed.
	f.now = f.now.Add(2 * time.Minute)
	code = f.code(email)
	for i := 0; i < domain.EmailSignInMaxAttempts; i++ {
		if _, err := f.signIn(email, otherCode(code), ""); !errors.Is(err, domain.ErrEmailCodeInvalid) {
			t.Fatalf("attempt %d err = %v", i, err)
		}
	}
	if _, err := f.signIn(email, code, ""); !errors.Is(err, domain.ErrEmailCodeInvalid) {
		t.Fatalf("sixth attempt err = %v", err)
	}
	// An expired code is refused.
	f.now = f.now.Add(2 * time.Minute)
	code = f.code(email)
	f.now = f.now.Add(domain.EmailSignInCodeTTL)
	if _, err := f.signIn(email, code, ""); !errors.Is(err, domain.ErrEmailCodeInvalid) {
		t.Fatalf("expired code err = %v", err)
	}

	// Only somebody with the right code learns that an account is disabled.
	if _, err := f.raw.Exec(f.ctx, `UPDATE users SET disabled_at=now() WHERE id=$1`, first.User.ID); err != nil {
		t.Fatal(err)
	}
	code = f.code(email)
	if _, err := f.signIn(email, otherCode(code), ""); !errors.Is(err, domain.ErrEmailCodeInvalid) {
		t.Fatalf("disabled, wrong code err = %v", err)
	}
	if _, err := f.signIn(email, code, ""); !errors.Is(err, domain.ErrAccountDisabled) {
		t.Fatalf("disabled err = %v", err)
	}
}

func TestEmailSignInAsksOnceForThePasswordOfAnUnverifiedAddress(t *testing.T) {
	f := newSignInFixture(t)
	email := integrationEmail()
	owner, _, err := f.db.Register(f.ctx, domain.RegisterParams{Username: uniqueUsername("pw"), Email: email, PasswordHash: f.hash, Now: f.now})
	if err != nil {
		t.Fatal(err)
	}
	code := f.code(email)
	// Asking for the password costs no attempt, however often it happens.
	for i := 0; i <= domain.EmailSignInMaxAttempts; i++ {
		if _, err := f.signIn(email, code, ""); !errors.Is(err, domain.ErrPasswordRequired) {
			t.Fatalf("no password err = %v", err)
		}
	}
	if _, err := f.signIn(email, code, "Wrong123"); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("wrong password err = %v", err)
	}
	result, err := f.signIn(email, code, "Correct1")
	if err != nil || result.Created || result.User.ID != owner.ID {
		t.Fatalf("with password = %+v, %v", result, err)
	}
	f.now = f.now.Add(2 * time.Minute)
	if result, err = f.signIn(email, f.code(email), ""); err != nil || result.User.ID != owner.ID {
		t.Fatalf("after verification = %+v, %v", result, err)
	}

	// Administrators keep to their password.
	admin := integrationEmail()
	if _, err := f.raw.Exec(f.ctx, `INSERT INTO users(email,username,password_hash,role,email_verified_at) VALUES($1,$2,$3,'admin',now())`, admin, uniqueUsername("adm"), f.hash); err != nil {
		t.Fatal(err)
	}
	if _, err := f.signIn(admin, f.code(admin), "Correct1"); !errors.Is(err, domain.ErrEmailCodeInvalid) {
		t.Fatalf("admin err = %v", err)
	}
}

func TestEmailSignInRequestLimits(t *testing.T) {
	f := newSignInFixture(t)
	request := func(email string, ip []byte) error {
		_, params, err := f.service.Issue(domain.Email(email), netip.MustParseAddr("203.0.113.7"), f.now)
		if err != nil {
			t.Fatal(err)
		}
		params.IPRateLimitKey = ip
		return f.db.CreateEmailSignInCode(f.ctx, params)
	}
	email, ip := integrationEmail(), randomHash()
	var limited domain.RateLimitedError
	for i := 0; i < domain.EmailSignInPerHour; i++ {
		if err := request(email, ip); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		if err := request(email, ip); !errors.As(err, &limited) || limited.RetryAfterSeconds != 60 {
			t.Fatalf("resend at once err = %v (%d)", err, limited.RetryAfterSeconds)
		}
		f.now = f.now.Add(domain.EmailSignInResendDelay)
	}
	if err := request(email, ip); !errors.As(err, &limited) || limited.RetryAfterSeconds != 55*60 {
		t.Fatalf("sixth request err = %v (%d)", err, limited.RetryAfterSeconds)
	}
	for i := domain.EmailSignInPerHour; i < domain.EmailSignInIPPerHour; i++ {
		if err := request(integrationEmail(), ip); err != nil {
			t.Fatalf("address %d: %v", i, err)
		}
	}
	if err := request(integrationEmail(), ip); !errors.Is(err, domain.ErrRateLimited) {
		t.Fatalf("address over the client limit err = %v", err)
	}
	// An undelivered code goes away; only the exact one.
	other := integrationEmail()
	_, params, err := f.service.Issue(domain.Email(other), netip.MustParseAddr("203.0.113.7"), f.now)
	if err != nil {
		t.Fatal(err)
	}
	params.IPRateLimitKey = randomHash()
	if err := f.db.CreateEmailSignInCode(f.ctx, params); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		hash []byte
		left int
	}{{randomHash(), 1}, {params.CodeHash, 0}} {
		if err := f.db.DropEmailSignInCode(f.ctx, other, step.hash); err != nil {
			t.Fatal(err)
		}
		var left int
		if err := f.raw.QueryRow(f.ctx, `SELECT count(*) FROM email_sign_in_codes WHERE email=$1`, other).Scan(&left); err != nil || left != step.left {
			t.Fatalf("codes left = %d, want %d, %v", left, step.left, err)
		}
	}
}

func TestIdentityChangeWithoutAPassword(t *testing.T) {
	f := newSignInFixture(t)
	subject := "001." + uuid.NewString()
	signed, err := f.db.AppleSignIn(f.ctx, domain.AppleSignInParams{Subject: subject, Username: uniqueUsername("apple"), PasswordHash: f.hash, Now: f.now})
	if err != nil {
		t.Fatal(err)
	}
	id := signed.User.ID
	if profile, err := f.db.AccountIdentity(f.ctx, id); err != nil || profile.Email != "" || profile.EmailVerified || !profile.AppleLinked {
		t.Fatalf("apple profile = %+v, %v", profile, err)
	}
	change := domain.UpdateIdentityParams{UserID: id, Username: uniqueUsername("ralph"), AppleSubject: subject, CodePepper: f.service.Secret, Now: f.now}
	renamed, err := f.db.UpdateIdentity(f.ctx, change)
	if err != nil || renamed.Username != change.Username || renamed.Email != "" || renamed.Phone != "" {
		t.Fatalf("rename = %+v, %v", renamed, err)
	}
	stranger := change
	stranger.AppleSubject = "002." + uuid.NewString()
	if _, err := f.db.UpdateIdentity(f.ctx, stranger); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("another apple id err = %v", err)
	}

	// A new address has to be proven when there is no password.
	email := integrationEmail()
	change.Email = email
	if _, err := f.db.UpdateIdentity(f.ctx, change); !errors.Is(err, domain.ErrEmailNotVerified) {
		t.Fatalf("unproven address err = %v", err)
	}
	change.NewEmailCode = f.code(email)
	if changed, err := f.db.UpdateIdentity(f.ctx, change); err != nil || changed.Email != email {
		t.Fatalf("proven address = %+v, %v", changed, err)
	}
	f.now = f.now.Add(2 * time.Minute)
	if result, err := f.signIn(email, f.code(email), ""); err != nil || result.User.ID != id {
		t.Fatalf("sign-in with the new address = %+v, %v", result, err)
	}

	// A code to the current address confirms too; a failed change keeps it.
	f.now = f.now.Add(2 * time.Minute)
	taken := uniqueUsername("taken")
	if _, _, err := f.db.Register(f.ctx, domain.RegisterParams{Username: taken, Email: integrationEmail(), PasswordHash: f.hash, Now: f.now}); err != nil {
		t.Fatal(err)
	}
	byCode := domain.UpdateIdentityParams{UserID: id, Username: taken, EmailCode: f.code(email), CodePepper: f.service.Secret, Now: f.now}
	if _, err := f.db.UpdateIdentity(f.ctx, byCode); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("taken name err = %v", err)
	}
	byCode.Username = uniqueUsername("free")
	if changed, err := f.db.UpdateIdentity(f.ctx, byCode); err != nil || changed.Username != byCode.Username || changed.Email != email {
		t.Fatalf("change by code = %+v, %v", changed, err)
	}
	if _, err := f.db.UpdateIdentity(f.ctx, byCode); !errors.Is(err, domain.ErrEmailCodeInvalid) {
		t.Fatalf("reused code err = %v", err)
	}

	// The password still allows an unproven address, which is then unverified.
	unproven := integrationEmail()
	if _, err := f.db.UpdateIdentity(f.ctx, domain.UpdateIdentityParams{UserID: id, Username: byCode.Username, Email: unproven, CurrentPassword: "Correct1", Now: f.now}); err != nil {
		t.Fatal(err)
	}
	if profile, err := f.db.AccountIdentity(f.ctx, id); err != nil || profile.Email != unproven || profile.EmailVerified {
		t.Fatalf("unproven profile = %+v, %v", profile, err)
	}
	if _, err := f.signIn(unproven, f.code(unproven), ""); !errors.Is(err, domain.ErrPasswordRequired) {
		t.Fatalf("unproven sign-in err = %v", err)
	}
}

// Deleting an account must not lock its Apple ID or its paid subscription out
// of a new one.
func TestDeletedAccountReleasesAppleIDAndSubscription(t *testing.T) {
	f := newSignInFixture(t)
	subject := "001." + uuid.NewString()
	email := integrationEmail()
	signIn := func() domain.AppleSignInResult {
		t.Helper()
		result, err := f.db.AppleSignIn(f.ctx, domain.AppleSignInParams{Subject: subject, Email: email, Username: uniqueUsername("apple"), PasswordHash: f.hash, Now: f.now})
		if err != nil {
			t.Fatalf("apple sign-in: %v", err)
		}
		return result
	}
	old := signIn().User
	oldID := old.ID
	purchase := domain.ApplyAppStoreTransactionParams{UserID: &oldID, AppAccountToken: &oldID, TransactionID: "t1", OriginalTransactionID: "move-" + uuid.NewString()[:8],
		ProductID: "com.livetrans.pro.monthly", Plan: "pro", Environment: "Sandbox", PurchasedAt: f.now, ExpiresAt: f.now.Add(30 * 24 * time.Hour), Now: f.now}
	if _, err := f.db.ApplyAppStoreTransaction(f.ctx, purchase); err != nil {
		t.Fatal(err)
	}
	f.code(email)

	// While the first account exists nobody else can take the subscription,
	// with or without the token that names it.
	bystander, _, err := f.db.Register(f.ctx, domain.RegisterParams{Username: uniqueUsername("by"), Email: integrationEmail(), PasswordHash: f.hash, Now: f.now})
	if err != nil {
		t.Fatal(err)
	}
	claim := purchase
	claim.UserID = &bystander.ID
	if _, err := f.db.ApplyAppStoreTransaction(f.ctx, claim); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("claim with token err = %v", err)
	}
	claim.AppAccountToken = nil
	if _, err := f.db.ApplyAppStoreTransaction(f.ctx, claim); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("claim without token err = %v", err)
	}

	if err := f.db.DeleteAccount(f.ctx, deleteParams(oldID, old.Username, f.now.Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := f.raw.QueryRow(f.ctx, `SELECT (SELECT count(*) FROM apple_identities WHERE user_id=$1)+(SELECT count(*) FROM email_sign_in_codes WHERE email=$2)+(SELECT count(*) FROM users WHERE id=$1 AND email_verified_at IS NOT NULL)`, oldID, email).Scan(&left); err != nil || left != 0 {
		t.Fatalf("left behind = %d, %v", left, err)
	}
	f.now = f.now.Add(2 * time.Minute)
	again := signIn()
	if !again.Created || again.User.ID == oldID {
		t.Fatalf("sign-in after deletion = %+v", again)
	}

	// Restore Purchases sends the same signed transaction, old token included.
	newID := again.User.ID
	purchase.UserID, purchase.Now = &newID, f.now
	moved, err := f.db.ApplyAppStoreTransaction(f.ctx, purchase)
	if err != nil || moved.UserID != newID || moved.Plan != "pro" {
		t.Fatalf("restore = %+v, %v", moved, err)
	}
	if active, err := f.db.ActiveEntitlement(f.ctx, newID, f.now.Add(10*24*time.Hour)); err != nil || active.Kind != "subscription" || active.ID != moved.EntitlementID {
		t.Fatalf("entitlement after restore = %+v, %v", active, err)
	}
	var revived int
	if err := f.raw.QueryRow(f.ctx, `SELECT count(*) FROM entitlements WHERE user_id=$1 AND revoked_at IS NULL`, oldID).Scan(&revived); err != nil || revived != 0 {
		t.Fatalf("deleted account got %d entitlements back, %v", revived, err)
	}
	// The next renewal notice follows the subscription, and it cannot be taken again.
	renewal := purchase
	renewal.UserID, renewal.TransactionID, renewal.PurchasedAt, renewal.ExpiresAt = nil, "t2", purchase.ExpiresAt, purchase.ExpiresAt.Add(30*24*time.Hour)
	if renewed, err := f.db.ApplyAppStoreTransaction(f.ctx, renewal); err != nil || renewed.UserID != newID || !renewed.ExpiresAt.Equal(renewal.ExpiresAt) {
		t.Fatalf("renewal = %+v, %v", renewed, err)
	}
	if _, err := f.db.ApplyAppStoreTransaction(f.ctx, claim); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("claim after the move err = %v", err)
	}
}

func TestAppleSignInVerifiesOnlyASharedAddress(t *testing.T) {
	f := newSignInFixture(t)
	for _, email := range []string{integrationEmail(), ""} {
		result, err := f.db.AppleSignIn(f.ctx, domain.AppleSignInParams{Subject: "001." + uuid.NewString(), Email: email, Username: uniqueUsername("apple"), PasswordHash: f.hash, Now: f.now})
		if err != nil {
			t.Fatal(err)
		}
		var verified bool
		if err := f.raw.QueryRow(f.ctx, `SELECT email_verified_at IS NOT NULL FROM users WHERE id=$1`, result.User.ID).Scan(&verified); err != nil || verified != (email != "") {
			t.Fatalf("email %q verified = %v, %v", email, verified, err)
		}
	}
}
