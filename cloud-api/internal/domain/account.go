package domain

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type UsageSummary struct {
	AudioSeconds int
	SessionCount int
	LastUsedAt   *time.Time
}

type AccountOverview struct {
	User        User
	Entitlement *Entitlement
	// PeriodStartsAt is when the entitlement's current period began: the
	// latest renewal for an App Store subscription, StartsAt otherwise.
	PeriodStartsAt time.Time
	Usage          UsageSummary
}

// EntitlementPeriod is an entitlement with the start of its current billing
// period.
type EntitlementPeriod struct {
	Entitlement
	PeriodStartsAt time.Time
}

// CurrentEntitlement picks the entitlement the account page describes from the
// user's non-revoked ones, latest expiry first. It is the active one, and its
// ExpiresAt covers entitlements that follow without a gap: a user who redeemed
// the next year early must not read as inactive or about to expire. Without an
// active one it is the first of the list.
func CurrentEntitlement(latestFirst []EntitlementPeriod, now time.Time) (EntitlementPeriod, bool) {
	if len(latestFirst) == 0 {
		return EntitlementPeriod{}, false
	}
	current := latestFirst[0]
	for _, value := range latestFirst {
		if value.ActiveAt(now) {
			current = value
			break
		}
	}
	if !current.ActiveAt(now) {
		return current, true
	}
	for extended := true; extended; {
		extended = false
		for _, value := range latestFirst {
			if !value.StartsAt.After(current.ExpiresAt) && value.ExpiresAt.After(current.ExpiresAt) {
				current.ExpiresAt, extended = value.ExpiresAt, true
			}
		}
	}
	return current, true
}

type AccountIdentity struct {
	Username    string
	Email       string
	MaskedPhone string
	// EmailVerified and AppleLinked tell a client how a change to the profile
	// can be confirmed without a password.
	EmailVerified bool
	AppleLinked   bool
}

type AccountUsage struct {
	SessionID       uuid.UUID  `json:"session_id"`
	StartedAt       time.Time  `json:"started_at"`
	EndedAt         *time.Time `json:"ended_at,omitempty"`
	DurationSeconds int        `json:"duration_seconds"`
	SourceLanguage  string     `json:"source_language,omitempty"`
	TargetLanguage  string     `json:"target_language,omitempty"`
}

// UpdateIdentityParams changes the caller's own profile. An empty Email or
// Phone keeps the current one. The change is confirmed by exactly one of
// AppleSubject (a verified Apple identity linked to the account), EmailCode (a
// code sent to the current, verified address) or CurrentPassword.
type UpdateIdentityParams struct {
	UserID          uuid.UUID
	Username        string
	Email           string
	Phone           string
	CurrentPassword string
	AppleSubject    string
	EmailCode       string
	// NewEmailCode proves the new address. It is optional with the password
	// and required otherwise.
	NewEmailCode string
	CodePepper   []byte
	Now          time.Time
}

// DeleteAccountParams carries the exact-username confirmation for one
// authenticated self-service deletion. Username must equal the currently
// stored username of exactly the account identified by UserID; it is never
// matched against any other account.
// LegacyUsername is shown for accounts created before usernames existed. It is
// not a valid username, so it can never belong to another account.
const LegacyUsername = "旧版用户"

type DeleteAccountParams struct {
	UserID   uuid.UUID
	Username string
	Now      time.Time
}

type AccountStore interface {
	UsageStatsStore
	AccountOverview(context.Context, uuid.UUID, time.Time) (AccountOverview, error)
	ListAccountUsage(context.Context, uuid.UUID, int, int) ([]AccountUsage, error)
	UpdateIdentity(context.Context, UpdateIdentityParams) (User, error)
	AccountIdentity(context.Context, uuid.UUID) (AccountIdentity, error)
	// DeleteAccount tombstones and anonymizes the caller's own account in one
	// transaction: it removes every login identity (email, username, phone),
	// invalidates the stored password credential, disables the account, revokes
	// all refresh token families and entitlements, terminates active
	// translation sessions, and clears/tombstones all encrypted history bodies.
	// It must never remove the users row itself, because audit_logs and redeemed
	// redemption_codes reference it. It reports domain.ErrForbidden for admin
	// accounts, domain.ErrConflict when the confirmed username does not match
	// the account's current username (including legacy empty usernames), and
	// domain.ErrNotFound for a missing account. Calling it again after a
	// committed deletion is an idempotent no-op that preserves all original
	// tombstone timestamps.
	DeleteAccount(context.Context, DeleteAccountParams) error
}
