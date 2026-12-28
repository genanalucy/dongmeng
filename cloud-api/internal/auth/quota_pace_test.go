package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

// paceStore counts how often the month is added up.
type paceStore struct {
	AuthorizationStore
	used  int64
	reads int
	err   error
}

func (s *paceStore) QuotaEntitlement(_ context.Context, _ uuid.UUID, now time.Time) (domain.QuotaEntitlement, error) {
	return domain.QuotaEntitlement{Plan: "pro", StartsAt: now.AddDate(0, 0, -1), ExpiresAt: now.AddDate(0, 0, 20)}, nil
}

func (s *paceStore) SpeechSeconds(context.Context, uuid.UUID, time.Time, time.Time) (int64, error) {
	s.reads++
	return s.used, s.err
}

func (s *paceStore) RecordSessionAudio(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, int, time.Time) error {
	return nil
}

func paceService(store *paceStore, total int64) (AuthorizationService, Claims) {
	claims := Claims{}
	claims.Subject = uuid.NewString()
	return AuthorizationService{Store: store, QuotaLimits: domain.QuotaLimits{"pro": total}, RunningQuota: NewQuotaPace()}, claims
}

func TestAPlentifulAllowanceIsNotAddedUpEverySecond(t *testing.T) {
	store := &paceStore{}
	service, claims := paceService(store, 3600)
	start := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	for second := range 60 {
		store.used = int64(second)
		if err := service.CheckRunningQuota(context.Background(), claims, start.Add(time.Duration(second)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if store.reads != 2 {
		t.Fatalf("added up %d times in a minute, want 2", store.reads)
	}
	// Someone else has an allowance of their own.
	claims.Subject = uuid.NewString()
	if err := service.CheckRunningQuota(context.Background(), claims, start.Add(time.Minute)); err != nil || store.reads != 3 {
		t.Fatalf("another account: %v, %d reads", err, store.reads)
	}
}

// However fast the audio is sent, and on however many connections, the look
// comes with the report that uses up the grace minute.
func TestTheEndIsNoticedInTime(t *testing.T) {
	for _, step := range []int{1, 8, 50} {
		store := &paceStore{used: 3400}
		service, claims := paceService(store, 3600)
		user := uuid.MustParse(claims.Subject)
		now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
		connections := []uuid.UUID{uuid.New(), uuid.New()}
		for tick := 1; ; tick++ {
			for _, connection := range connections {
				service.RunningQuota.report(user, connection, tick*step)
				store.used += int64(step)
			}
			err := service.CheckRunningQuota(context.Background(), claims, now)
			if out := store.used >= 3600+domain.QuotaGraceSeconds; out != errors.Is(err, domain.ErrQuotaExhausted) {
				t.Fatalf("step %d: %d seconds used, %v", step, store.used, err)
			} else if out {
				break
			}
			now = now.Add(100 * time.Millisecond)
		}
		if again := service.CheckRunningQuota(context.Background(), claims, now); !errors.Is(again, domain.ErrQuotaExhausted) {
			t.Fatalf("asked again: %v", again)
		}
	}
}

func TestAFailedLookIsNotRemembered(t *testing.T) {
	store := &paceStore{err: errors.New("database down")}
	service, claims := paceService(store, 3600)
	now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	for range 2 {
		if service.CheckRunningQuota(context.Background(), claims, now) == nil {
			t.Fatal("no error")
		}
	}
	if store.reads != 2 {
		t.Fatalf("%d reads", store.reads)
	}
}

// Nobody is remembered for long after the last look.
func TestQuotaPaceForgets(t *testing.T) {
	pace := NewQuotaPace()
	now := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	for i := range 5000 {
		user, at := uuid.New(), now.Add(time.Duration(i)*time.Second)
		_, before := pace.resting(user, at)
		pace.rest(user, before, 100_000, at)
	}
	if len(pace.accounts) > 200 {
		t.Fatalf("%d accounts remembered", len(pace.accounts))
	}
}
