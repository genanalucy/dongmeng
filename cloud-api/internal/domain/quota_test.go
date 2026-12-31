package domain

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func day(year int, month time.Month, date int) time.Time {
	return time.Date(year, month, date, 9, 30, 0, 0, time.UTC)
}

func TestQuotaPeriod(t *testing.T) {
	for _, tt := range []struct {
		name                              string
		start, end, now, wantFrom, wantTo time.Time
	}{
		{"trial is one period", day(2026, 12, 1), day(2026, 12, 4), day(2026, 12, 2), day(2026, 12, 1), day(2026, 12, 4)},
		{"monthly subscription is one period", day(2026, 12, 5), day(2027, 1, 5), day(2026, 12, 30), day(2026, 12, 5), day(2027, 1, 5)},
		{"renewed early: the ending month still counts", day(2027, 1, 5), day(2027, 2, 5), day(2027, 1, 4), day(2026, 12, 5), day(2027, 1, 5)},
		{"yearly: first month", day(2026, 12, 5), day(2027, 12, 5), day(2026, 12, 5), day(2026, 12, 5), day(2027, 1, 5)},
		{"yearly: renews exactly on the day", day(2026, 12, 5), day(2027, 12, 5), day(2027, 1, 5), day(2027, 1, 5), day(2027, 2, 5)},
		{"month end is clamped", day(2027, 1, 31), day(2028, 1, 31), day(2027, 2, 10), day(2027, 1, 31), day(2027, 2, 28)},
		{"and returns to the 31st", day(2027, 1, 31), day(2028, 1, 31), day(2027, 3, 5), day(2027, 2, 28), day(2027, 3, 31)},
		{"the last piece stops at the end", day(2026, 1, 1), day(2026, 12, 27), day(2026, 12, 20), day(2026, 12, 1), day(2026, 12, 27)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			from, to := QuotaPeriod(tt.start, tt.end, tt.now)
			if !from.Equal(tt.wantFrom) || !to.Equal(tt.wantTo) {
				t.Fatalf("QuotaPeriod() = %s to %s, want %s to %s", from, to, tt.wantFrom, tt.wantTo)
			}
		})
	}
}

func TestAccountQuotaExhausted(t *testing.T) {
	quota := AccountQuota{SecondsTotal: 600, SecondsUsed: 600}
	if !quota.Exhausted(0) || quota.Exhausted(QuotaGraceSeconds) {
		t.Fatal("grace seconds must apply only when asked for")
	}
	if (AccountQuota{SecondsUsed: 1 << 40}).Exhausted(0) {
		t.Fatal("a plan without a limit never runs out")
	}
}

func TestCurrentEntitlement(t *testing.T) {
	now := day(2026, 12, 20)
	period := func(from, to time.Time) EntitlementPeriod {
		return EntitlementPeriod{Entitlement: Entitlement{ID: uuid.New(), StartsAt: from, ExpiresAt: to}, PeriodStartsAt: from}
	}
	running := period(day(2026, 1, 1), day(2027, 1, 1))
	next := period(day(2027, 1, 1), day(2028, 1, 1))
	expired := period(day(2025, 1, 1), day(2026, 1, 1))

	if _, ok := CurrentEntitlement(nil, now); ok {
		t.Fatal("no entitlement must report none")
	}
	// A year redeemed early starts later; the user is active now and covered
	// until the end of the second year.
	if got, ok := CurrentEntitlement([]EntitlementPeriod{next, running, expired}, now); !ok || got.ID != running.ID || !got.ExpiresAt.Equal(next.ExpiresAt) || !got.PeriodStartsAt.Equal(running.StartsAt) {
		t.Fatalf("stacked = %+v, %v", got, ok)
	}
	// A gap does not count as cover.
	later := period(day(2027, 3, 1), day(2028, 3, 1))
	if got, _ := CurrentEntitlement([]EntitlementPeriod{later, running}, now); !got.ExpiresAt.Equal(running.ExpiresAt) {
		t.Fatalf("gap = %+v", got)
	}
	if got, ok := CurrentEntitlement([]EntitlementPeriod{expired}, now); !ok || got.ID != expired.ID || !got.ExpiresAt.Equal(expired.ExpiresAt) {
		t.Fatalf("expired = %+v, %v", got, ok)
	}
}
