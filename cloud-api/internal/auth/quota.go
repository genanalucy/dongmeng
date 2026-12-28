package auth

import (
	"context"
	"fmt"
	"math"
	"sync"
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
func (s AuthorizationService) checkQuota(ctx context.Context, userID uuid.UUID, grace int64, now time.Time) (domain.AccountQuota, error) {
	if len(s.QuotaLimits) == 0 {
		return domain.AccountQuota{}, nil
	}
	quota, err := s.AccountQuota(ctx, userID, now)
	if err != nil {
		return quota, err
	}
	if quota.Exhausted(grace) {
		return quota, domain.ErrQuotaExhausted
	}
	return quota, nil
}

// quotaPaceMax bounds how late a refund or usage that another Cloud process
// recorded is seen.
const quotaPaceMax = 30 * time.Second

// QuotaPace spares running translations most looks at the allowance. Every
// speaker is checked once a second, and adding up a busy month takes tens of
// milliseconds: 100 of them would keep three processors occupied. Everything
// the Agents report passes here, so counting on from the last look tells when
// the allowance can have run out, however fast a client sends.
type QuotaPace struct {
	mu       sync.Mutex
	accounts map[uuid.UUID]*accountPace
	swept    time.Time
}

type accountPace struct {
	connections map[uuid.UUID]int // seconds each connection reported so far
	reported    int64             // their growth, the first report counted whole
	limit       int64             // reported at which the allowance has run out
	until       time.Time
}

func NewQuotaPace() *QuotaPace { return &QuotaPace{accounts: map[uuid.UUID]*accountPace{}} }

func (p *QuotaPace) report(user, connection uuid.UUID, seconds int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	// An account nobody looked at yet has nothing to count on from.
	if x := p.accounts[user]; x != nil && seconds > x.connections[connection] {
		x.reported += int64(seconds - x.connections[connection])
		x.connections[connection] = seconds
	}
}

// resting reports whether no look is needed, and otherwise what was reported
// before the look that follows.
func (p *QuotaPace) resting(user uuid.UUID, now time.Time) (bool, int64) {
	if p == nil {
		return false, 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	x := p.accounts[user]
	if x == nil {
		// Counting starts before the look, so nothing in between is missed.
		x = &accountPace{connections: map[uuid.UUID]int{}, until: now}
		p.accounts[user] = x
	}
	return now.Before(x.until) && x.reported < x.limit, x.reported
}

func (p *QuotaPace) rest(user uuid.UUID, before, left int64, now time.Time) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if x := p.accounts[user]; x != nil {
		x.limit, x.until = before+left, now.Add(quotaPaceMax)
	}
	if now.Sub(p.swept) < quotaPaceMax {
		return
	}
	p.swept = now
	for id, x := range p.accounts {
		// Later than any look still under way.
		if now.Sub(x.until) > 2*quotaPaceMax {
			delete(p.accounts, id)
		}
	}
}

// CheckRunningQuota is checkQuota for a translation already under way. It
// looks again only when the allowance could have run out since the last look.
func (s AuthorizationService) CheckRunningQuota(ctx context.Context, claims Claims, now time.Time) error {
	userID, err := uuid.Parse(claims.Subject)
	if err != nil {
		return domain.ErrUnauthorized
	}
	resting, before := s.RunningQuota.resting(userID, now)
	if resting {
		return nil
	}
	quota, err := s.checkQuota(ctx, userID, domain.QuotaGraceSeconds, now)
	if err != nil {
		return err
	}
	left := quota.SecondsTotal + domain.QuotaGraceSeconds - quota.SecondsUsed
	if quota.SecondsTotal == 0 { // no limit
		left = math.MaxInt32
	}
	s.RunningQuota.rest(userID, before, left, now)
	return nil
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
	s.RunningQuota.report(userID, connection, seconds)
	return store.RecordSessionAudio(ctx, userID, sessionID, jti, connection, seconds, now.UTC())
}
