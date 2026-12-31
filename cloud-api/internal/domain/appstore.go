package domain

import (
	"time"

	"github.com/google/uuid"
)

// Subscription plans sold through the App Store.
const (
	PlanFree = "free"
	PlanPro  = "pro"
	PlanMax  = "max"
)

func ValidPaidPlan(plan string) bool { return plan == PlanPro || plan == PlanMax }

// ApplyAppStoreTransactionParams is one verified App Store transaction.
//
// UserID is set when the signed-in client submits the transaction (purchase or
// restore) and nil for server notifications, which can only update a
// subscription already bound to an account (or one whose appAccountToken names
// an existing account).
type ApplyAppStoreTransactionParams struct {
	UserID                *uuid.UUID
	AppAccountToken       *uuid.UUID
	TransactionID         string
	OriginalTransactionID string
	ProductID             string
	Plan                  string
	Environment           string
	PurchasedAt           time.Time
	ExpiresAt             time.Time
	RevokedAt             *time.Time
	// SignedAt is when Apple signed this copy of the transaction.
	SignedAt time.Time
	Now                   time.Time
}

func (p ApplyAppStoreTransactionParams) Valid() bool {
	return p.TransactionID != "" && len(p.TransactionID) <= 64 &&
		p.OriginalTransactionID != "" && len(p.OriginalTransactionID) <= 64 &&
		p.ProductID != "" && len(p.ProductID) <= 128 &&
		ValidPaidPlan(p.Plan) && p.Environment != "" &&
		!p.PurchasedAt.IsZero() && p.ExpiresAt.After(p.PurchasedAt) && !p.Now.IsZero()
}

// AppStoreSubscription is the stored state of one App Store subscription.
type AppStoreSubscription struct {
	OriginalTransactionID string     `json:"original_transaction_id"`
	UserID                uuid.UUID  `json:"-"`
	EntitlementID         uuid.UUID  `json:"-"`
	ProductID             string     `json:"product_id"`
	Plan                  string     `json:"plan"`
	Environment           string     `json:"environment"`
	ExpiresAt             time.Time  `json:"expires_at"`
	RevokedAt             *time.Time `json:"revoked_at,omitempty"`
}

func (s AppStoreSubscription) ActiveAt(now time.Time) bool {
	return s.RevokedAt == nil && now.Before(s.ExpiresAt)
}

type AppStoreNotificationRecord struct {
	NotificationUUID      string
	NotificationType      string
	Subtype               string
	OriginalTransactionID string
	ReceivedAt            time.Time
}
