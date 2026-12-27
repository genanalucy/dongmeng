package auth

import (
	"context"
	"fmt"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

func (s AuthorizationService) quotaStore() (domain.QuotaStore, error) {
	store, ok := s.Store.(domain.QuotaStore)
	if !ok {
		return nil, fmt.Errorf("%w: store does not support usage quotas", domain.ErrInvalid)
	}
	return store, nil
}

// AccountQuota reads the user's allowance for the current month. It reports
// domain.ErrNoEntitlement for a user without an active plan.
func (s AuthorizationService) AccountQuota(ctx context.Context, userID uuid.UUID, now time.Time) (domain.AccountQuota, error) {
	store, err := s.quotaStore()
	if err != nil {
		return domain.AccountQuota{}, err
	}
	now = now.UTC()
	entitlement, err := store.QuotaEntitlement(ctx, userID, now)
	if err != nil {
		return domain.AccountQuota{}, fmt.Errorf("quota entitlement: %w", err)
	}
	quota := domain.AccountQuota{Plan: entitlement.Plan, SecondsTotal: s.QuotaLimits[entitlement.Plan]}
	quota.PeriodStart, quota.PeriodEnd = domain.QuotaPeriod(entitlement.StartsAt, entitlement.ExpiresAt, now)
	if quota.SecondsUsed, err = store.SpeechSeconds(ctx, userID, quota.PeriodStart, quota.PeriodEnd); err != nil {
		return domain.AccountQuota{}, fmt.Errorf("quota usage: %w", err)
	}
	return quota, nil
}

// checkQuota refuses with domain.ErrQuotaExhausted once the allowance plus
// grace is used up. It does nothing while allowances are off.
func (s AuthorizationService) checkQuota(ctx context.Context, userID uuid.UUID, grace int64, now time.Time) error {
	if len(s.QuotaLimits) == 0 {
		return nil
	}
	quota, err := s.AccountQuota(ctx, userID, now)
	if err != nil {
		return err
	}
	if quota.Exhausted(grace) {
		return domain.ErrQuotaExhausted
	}
	return nil
}

// CheckRunningQuota is checkQuota for a translation already under way.
func (s AuthorizationService) CheckRunningQuota(ctx context.Context, claims Claims, now time.Time) error {
	userID, err := uuid.Parse(claims.Subject)
	if err != nil {
		return domain.ErrUnauthorized
	}
	return s.checkQuota(ctx, userID, domain.QuotaGraceSeconds, now)
}

// RecordSessionAudio stores the speech seconds one Agent connection measured
// so far. Identity comes only from the verified token. A session that just
// ended still counts, because the last report can arrive after the end.
func (s AuthorizationService) RecordSessionAudio(ctx context.Context, token string, connection uuid.UUID, seconds int, now time.Time) error {
	store, err := s.quotaStore()
	if err != nil {
		return err
	}
	if connection == uuid.Nil || seconds < 1 {
		return fmt.Errorf("%w: invalid session audio report", domain.ErrInvalid)
	}
	claims, err := s.Tokens.ParseRunningTranslationAt(token, now.UTC())
	if err != nil {
		return domain.ErrUnauthorized
	}
	userID, userErr := uuid.Parse(claims.Subject)
	sessionID, sessionErr := uuid.Parse(claims.SessionID)
	jti, jtiErr := uuid.Parse(claims.ID)
	if userErr != nil || sessionErr != nil || jtiErr != nil {
		return domain.ErrUnauthorized
	}
	return store.RecordSessionAudio(ctx, userID, sessionID, jti, connection, seconds, now.UTC())
}
