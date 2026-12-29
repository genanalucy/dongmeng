//go:build integration

package integration_test

import (
	"errors"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

// What a client got wrong is its own mistake, never a failure of the server:
// an internal error is logged as ours and asks the client to try again.
func TestStoreRefusesWhatTheCallerGotWrong(t *testing.T) {
	f := newSignInFixture(t)
	user := f.user(uniqueUsername("refused"))
	const nul = "a\x00b" // JSON and a query string can carry it, PostgreSQL text cannot
	for name, test := range map[string]struct {
		call func() error
		want error
	}{
		"usage for an unknown session": {func() error {
			return f.db.CreateUsageRecord(f.ctx, domain.CreateUsageParams{UserID: user, SessionID: uuid.New(), AudioSeconds: 5, Now: f.now})
		}, domain.ErrNotFound},
		"artifact for an unknown consent": {func() error {
			_, err := f.db.CreateFeedbackArtifact(f.ctx, domain.CreateArtifactParams{UserID: user, ConsentID: uuid.New(), ObjectKey: "k", Now: f.now, ExpiresAt: f.now.Add(time.Hour)})
			return err
		}, domain.ErrNotFound},
		"device id with a zero byte": {func() error {
			return f.db.CreateSession(f.ctx, integrationSession(user, uuid.New(), nul, f.now.Add(time.Hour)), f.now)
		}, domain.ErrInvalid},
		"search with a zero byte": {func() error {
			_, err := f.db.ListUsers(f.ctx, nul, 20, 0)
			return err
		}, domain.ErrInvalid},
		"batch name with a zero byte": {func() error {
			_, err := f.db.CreateCodeBatch(f.ctx, domain.CreateBatchParams{AdminID: user, Name: nul, DurationDays: 365, Now: f.now})
			return err
		}, domain.ErrInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			if err := test.call(); !errors.Is(err, test.want) {
				t.Fatalf("%v, want %v", err, test.want)
			}
		})
	}
}
