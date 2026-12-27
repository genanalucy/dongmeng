package domain

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Plans an allowance can be set for. A trial and a redeemed 365-day package
// are entitlement kinds; pro and max come from the App Store subscription.
const (
	QuotaPlanTrial   = "trial"
	QuotaPlanPackage = "package"
	QuotaPlanPro     = PlanPro
	QuotaPlanMax     = PlanMax
)

// QuotaGraceSeconds is how far a running translation may go past the
// allowance, so the sentence being spoken is not cut in half. Starting a new
// session gets no grace.
const QuotaGraceSeconds = 60

// QuotaLimits holds the speech seconds each plan includes per month. A plan
// that is missing or 0 has no limit. Empty limits turn allowances off.
type QuotaLimits map[string]int64

// DefaultQuotaLimits is the monthly speech allowance of each plan, in seconds.
// QUOTA_MONTHLY_MINUTES overrides single plans.
func DefaultQuotaLimits() QuotaLimits {
	return QuotaLimits{QuotaPlanTrial: 30 * 60, QuotaPlanPackage: 3 * 3600, QuotaPlanPro: 3 * 3600, QuotaPlanMax: 8 * 3600}
}

// QuotaEntitlement is the active entitlement an allowance is read from.
// StartsAt is the current billing period of a renewing subscription.
type QuotaEntitlement struct {
	Plan      string
	StartsAt  time.Time
	ExpiresAt time.Time
}

// AccountQuota is one user's allowance for the current month. SecondsTotal is
// 0 when the plan has no limit.
type AccountQuota struct {
	Plan         string
	PeriodStart  time.Time
	PeriodEnd    time.Time
	SecondsTotal int64
	SecondsUsed  int64
}

// Exhausted reports whether the allowance plus grace seconds is used up.
func (q AccountQuota) Exhausted(grace int64) bool {
	return q.SecondsTotal > 0 && q.SecondsUsed >= q.SecondsTotal+grace
}

// QuotaStore reads and records the speech seconds behind allowances.
type QuotaStore interface {
	// QuotaEntitlement picks the best active entitlement (max, pro, package,
	// trial) and reports ErrNoEntitlement when there is none.
	QuotaEntitlement(context.Context, uuid.UUID, time.Time) (QuotaEntitlement, error)
	// SpeechSeconds totals the sessions that started in [since, until).
	SpeechSeconds(ctx context.Context, user uuid.UUID, since, until time.Time) (int64, error)
	// RecordSessionAudio raises one Agent connection's running total. The
	// session may already have ended; an unknown one is ErrUnauthorized.
	RecordSessionAudio(ctx context.Context, user, session, jti, connection uuid.UUID, seconds int, now time.Time) error
}

// QuotaPeriod returns the allowance month containing now. Anything longer
// than one billing month (a yearly subscription, a 365-day package) is cut
// into calendar months counted from its first day.
func QuotaPeriod(start, end, now time.Time) (time.Time, time.Time) {
	start, end, now = start.UTC(), end.UTC(), now.UTC()
	// Apple renews up to a day before the period is over. Until then the month
	// that is ending still counts.
	if now.Before(start) {
		return addMonths(start, -1), start
	}
	if end.Sub(start) <= 32*24*time.Hour {
		return start, end
	}
	months := 0
	for next := addMonths(start, 1); !next.After(now) && next.Before(end); next = addMonths(start, months+1) {
		months++
	}
	from, to := addMonths(start, months), addMonths(start, months+1)
	if to.After(end) {
		to = end
	}
	return from, to
}

// addMonths keeps the day of the month, or uses the last day when the month
// is shorter (31 January + 1 month = 28 or 29 February).
func addMonths(value time.Time, months int) time.Time {
	first := time.Date(value.Year(), value.Month()+time.Month(months), 1, value.Hour(), value.Minute(), value.Second(), value.Nanosecond(), time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(value.Day(), last)-1)
}
