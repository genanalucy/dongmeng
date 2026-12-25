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

// Devices report their model on sign-in, keep the link through refresh
// rotation, and can be signed out one at a time or all but the caller.
func TestDeviceListAndRemoteSignOut(t *testing.T) {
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

	hash, err := auth.HashPassword("device-list-password-1")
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
	now := time.Now().UTC().Truncate(time.Microsecond)
	manager := auth.RefreshManager{Store: db}
	signIn := func(user uuid.UUID, device domain.DeviceInfo, at time.Time) auth.RefreshIssue {
		t.Helper()
		issue, err := manager.Issue(ctx, user, 24*time.Hour, at)
		if err != nil {
			t.Fatal("issue refresh token")
		}
		if device.InstallID != "" {
			if err := db.RecordDevice(ctx, user, issue.Token.FamilyID, device, at); err != nil {
				t.Fatalf("record device: %v", err)
			}
		}
		return issue
	}
	live := func(issue auth.RefreshIssue) bool {
		t.Helper()
		var revoked *time.Time
		if err := raw.QueryRow(ctx, `SELECT revoked_at FROM refresh_tokens WHERE id=$1`, issue.Token.ID).Scan(&revoked); err != nil {
			t.Fatal("read token")
		}
		return revoked == nil
	}
	listed := func(user uuid.UUID) map[string]domain.Device {
		t.Helper()
		devices, err := db.ListDevices(ctx, user)
		if err != nil {
			t.Fatal("list devices")
		}
		out := map[string]domain.Device{}
		for _, d := range devices {
			out[d.InstallID] = d
		}
		return out
	}

	phone := signIn(owner, domain.DeviceInfo{InstallID: "phone", Platform: "ios", Model: "iPhone 16 Pro", AppVersion: "1.4.0"}, now)
	tablet := signIn(owner, domain.DeviceInfo{InstallID: "tablet", Platform: "ipados", Model: "iPad Air", Virtual: "simulator"}, now.Add(time.Minute))
	legacy := signIn(owner, domain.DeviceInfo{}, now.Add(2*time.Minute)) // an app version that reports no device
	strange := signIn(other, domain.DeviceInfo{InstallID: "stranger", Platform: "android", Model: "Pixel 9"}, now)

	devices := listed(owner)
	if len(devices) != 2 || devices["phone"].Model != "iPhone 16 Pro" || devices["phone"].Platform != "ios" || devices["phone"].AppVersion != "1.4.0" || devices["tablet"].Model != "iPad Air" || devices["tablet"].Virtual != "simulator" || devices["phone"].Virtual != "" {
		t.Fatalf("devices = %+v", devices)
	}

	// Rotation keeps the device link: signing the phone out revokes the rotated token too.
	rotated, err := manager.Rotate(ctx, phone.Plaintext, 24*time.Hour, now.Add(3*time.Minute))
	if err != nil {
		t.Fatal("rotate")
	}
	var install string
	if err := raw.QueryRow(ctx, `SELECT install_id FROM refresh_tokens WHERE id=$1`, rotated.Token.ID).Scan(&install); err != nil || install != "phone" {
		t.Fatalf("rotated token install = %q", install)
	}

	// The answer was lost: the phone retries with the token it still has.
	lost := rotated
	rotated, err = manager.Rotate(ctx, phone.Plaintext, 24*time.Hour, now.Add(3*time.Minute+30*time.Second))
	if err != nil {
		t.Fatalf("retry rotation: %v", err)
	}
	install = ""
	if err := raw.QueryRow(ctx, `SELECT install_id FROM refresh_tokens WHERE id=$1`, rotated.Token.ID).Scan(&install); err != nil || install != "phone" {
		t.Fatalf("retried token install = %q", install)
	}
	if live(lost) || !live(rotated) {
		t.Fatal("retry kept the lost replacement")
	}

	// Another user's device cannot be signed out.
	if err := db.SignOutDevice(ctx, owner, listed(other)["stranger"].ID, now.Add(4*time.Minute)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("foreign sign-out err = %v", err)
	}
	if err := db.SignOutDevice(ctx, owner, devices["tablet"].ID, now.Add(4*time.Minute)); err != nil {
		t.Fatalf("sign out tablet: %v", err)
	}
	if live(tablet) || !live(rotated) || !live(legacy) || !live(strange) {
		t.Fatal("signing out the tablet touched the wrong tokens")
	}
	if _, ok := listed(owner)["tablet"]; ok {
		t.Fatal("signed-out tablet still listed")
	}
	if err := db.SignOutDevice(ctx, owner, devices["tablet"].ID, now.Add(5*time.Minute)); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("second sign-out err = %v", err)
	}

	// Signing in again brings it back.
	tablet = signIn(owner, domain.DeviceInfo{InstallID: "tablet", Platform: "ipados"}, now.Add(6*time.Minute))
	if d, ok := listed(owner)["tablet"]; !ok || d.Model != "iPad Air" || d.Virtual != "" {
		t.Fatalf("tablet after new sign-in = %+v", d)
	}

	// Signing out every other device keeps only the caller's family, and also
	// revokes the family no device was linked to.
	if err := db.SignOutOtherDevices(ctx, owner, auth.HashSecret(phone.Plaintext), "phone", now.Add(7*time.Minute)); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("rotated-away token err = %v", err)
	}
	if err := db.SignOutOtherDevices(ctx, owner, auth.HashSecret(rotated.Plaintext), "phone", now.Add(7*time.Minute)); err != nil {
		t.Fatalf("sign out others: %v", err)
	}
	if !live(rotated) || live(tablet) || live(legacy) || !live(strange) {
		t.Fatal("sign out others kept or revoked the wrong tokens")
	}
	if devices := listed(owner); len(devices) != 1 || devices["phone"].Model != "iPhone 16 Pro" {
		t.Fatalf("devices after sign out others = %+v", devices)
	}

	// A device that logs out itself, or whose tokens lapse, is no longer listed.
	laptop := signIn(owner, domain.DeviceInfo{InstallID: "laptop", Platform: "macos", Model: "MacBook Air"}, now.Add(8*time.Minute))
	if _, ok := listed(owner)["laptop"]; !ok {
		t.Fatal("signed-in laptop not listed")
	}
	if err := db.RevokeRefreshToken(ctx, auth.HashSecret(laptop.Plaintext), time.Now().UTC()); err != nil {
		t.Fatalf("log out laptop: %v", err)
	}
	if _, ok := listed(owner)["laptop"]; ok {
		t.Fatal("logged-out laptop still listed")
	}
	if _, err := raw.Exec(ctx, `UPDATE refresh_tokens SET created_at=$2, expires_at=$3 WHERE id=$1`, rotated.Token.ID, now.Add(-48*time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatalf("expire phone token: %v", err)
	}
	if devices := listed(owner); len(devices) != 0 {
		t.Fatalf("device with only expired tokens listed: %+v", devices)
	}
}

// A refresh that is rotating the device's token while it is signed out
// remotely must not leave the freshly issued token alive, and recording the
// device after that refresh must not list it again.
func TestDeviceSignOutWaitsForInFlightRotation(t *testing.T) {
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

	hash, err := auth.HashPassword("device-race-password-1")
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
	manager := auth.RefreshManager{Store: db}
	issue, err := manager.Issue(ctx, owner, 24*time.Hour, now)
	if err != nil {
		t.Fatal("issue refresh token")
	}
	device := domain.DeviceInfo{InstallID: "phone", Platform: "ios", Model: "iPhone 16"}
	if err := db.RecordDevice(ctx, owner, issue.Token.FamilyID, device, now); err != nil {
		t.Fatalf("record device: %v", err)
	}
	devices, err := db.ListDevices(ctx, owner)
	if err != nil || len(devices) != 1 {
		t.Fatalf("devices = %+v, %v", devices, err)
	}

	// Rotation half done: the old token is locked and its replacement
	// inserted, but the transaction has not committed yet.
	rotation, err := raw.Begin(ctx)
	if err != nil {
		t.Fatal("begin rotation")
	}
	defer func() { _ = rotation.Rollback(context.Background()) }()
	if _, err := rotation.Exec(ctx, `SELECT id FROM refresh_tokens WHERE id=$1 FOR UPDATE`, issue.Token.ID); err != nil {
		t.Fatal("lock old token")
	}
	var fresh uuid.UUID
	if err := rotation.QueryRow(ctx, `INSERT INTO refresh_tokens(user_id,family_id,token_hash,expires_at,install_id) VALUES($1,$2,$3,$4,'phone') RETURNING id`,
		owner, issue.Token.FamilyID, auth.HashSecret("in-flight-rotation"), now.Add(24*time.Hour)).Scan(&fresh); err != nil {
		t.Fatal("insert rotated token")
	}

	done := make(chan error, 1)
	go func() { done <- db.SignOutDevice(ctx, owner, devices[0].ID, now.Add(time.Minute)) }()
	select {
	case err := <-done:
		t.Fatalf("sign-out finished while a rotation held the token: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if _, err := rotation.Exec(ctx, `UPDATE refresh_tokens SET revoked_at=$2,replaced_by_id=$3 WHERE id=$1`, issue.Token.ID, time.Now().UTC(), fresh); err != nil {
		t.Fatalf("finish rotation: %v", err)
	}
	if err := rotation.Commit(ctx); err != nil {
		t.Fatal("commit rotation")
	}
	if err := <-done; err != nil {
		t.Fatalf("sign out: %v", err)
	}
	var revoked *time.Time
	if err := raw.QueryRow(ctx, `SELECT revoked_at FROM refresh_tokens WHERE id=$1`, fresh).Scan(&revoked); err != nil || revoked == nil {
		t.Fatalf("token issued by the in-flight rotation survived the sign-out (err %v)", err)
	}

	// The refresh handler records the device after rotating; that must not
	// bring the signed-out device back.
	if err := db.RecordDevice(ctx, owner, issue.Token.FamilyID, device, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("record after sign-out: %v", err)
	}
	if devices, err := db.ListDevices(ctx, owner); err != nil || len(devices) != 0 {
		t.Fatalf("signed-out device listed again: %+v, %v", devices, err)
	}
}
