package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/dngmeng/cloud-api/internal/appstore"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

const maxSignedTransactionsPerRequest = 20

// signedDataDecoder is satisfied by appstore.Verifier.
type signedDataDecoder interface {
	Decode(signed string, out any) error
}

// AppStoreOptions enables App Store purchases. Products maps App Store product
// IDs to plans ("pro"/"max"); only listed auto-renewable products are honored.
type AppStoreOptions struct {
	Verifier     signedDataDecoder
	BundleIDs    []string
	Environments []string
	Products     map[string]string
}

func (o *AppStoreOptions) enabled() bool {
	return o != nil && o.Verifier != nil && len(o.BundleIDs) > 0 && len(o.Environments) > 0 && len(o.Products) > 0
}

func contains(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

type appStoreStore interface {
	ApplyAppStoreTransaction(context.Context, domain.ApplyAppStoreTransactionParams) (domain.AppStoreSubscription, error)
	CurrentAppStoreSubscription(context.Context, uuid.UUID, time.Time) (domain.AppStoreSubscription, error)
	RecordAppStoreNotification(context.Context, domain.AppStoreNotificationRecord) error
}

var (
	errTransactionRejected = errors.New("transaction rejected")
	errTransactionSkipped  = errors.New("transaction skipped")
	// An upgrade replaced it: that other transaction decides.
	errTransactionReplaced = errors.New("transaction replaced")
)

// transactionParams verifies one signed transaction and maps it to a plan.
// errTransactionSkipped marks genuine transactions this service does not
// sell as subscriptions (consumables, unlisted products, other environments).
func (a api) transactionParams(signed string, now time.Time) (domain.ApplyAppStoreTransactionParams, string, error) {
	var tx appstore.Transaction
	if err := a.appStore.Verifier.Decode(signed, &tx); err != nil {
		return domain.ApplyAppStoreTransactionParams{}, "", errTransactionRejected
	}
	if !contains(a.appStore.BundleIDs, tx.BundleID) {
		return domain.ApplyAppStoreTransactionParams{}, "", errTransactionRejected
	}
	if !contains(a.appStore.Environments, tx.Environment) {
		return domain.ApplyAppStoreTransactionParams{}, tx.OriginalTransactionID, errTransactionSkipped
	}
	plan, known := a.appStore.Products[tx.ProductID]
	if tx.Type != appstore.TypeAutoRenewable || !known {
		return domain.ApplyAppStoreTransactionParams{}, tx.OriginalTransactionID, errTransactionSkipped
	}
	if tx.IsUpgraded {
		return domain.ApplyAppStoreTransactionParams{}, tx.OriginalTransactionID, errTransactionReplaced
	}
	params := domain.ApplyAppStoreTransactionParams{
		TransactionID:         tx.TransactionID,
		OriginalTransactionID: tx.OriginalTransactionID,
		ProductID:             tx.ProductID,
		Plan:                  plan,
		Environment:           tx.Environment,
		PurchasedAt:           appstore.Millis(tx.PurchaseDate),
		ExpiresAt:             appstore.Millis(tx.ExpiresDate),
		SignedAt:              appstore.Millis(tx.SignedDate),
		Now:                   now,
	}
	if revoked := appstore.Millis(tx.RevocationDate); !revoked.IsZero() {
		params.RevokedAt = &revoked
	}
	if tx.AppAccountToken != "" {
		token, err := uuid.Parse(tx.AppAccountToken)
		if err != nil {
			return domain.ApplyAppStoreTransactionParams{}, "", errTransactionRejected
		}
		params.AppAccountToken = &token
	}
	if !params.Valid() {
		return domain.ApplyAppStoreTransactionParams{}, "", errTransactionRejected
	}
	return params, tx.OriginalTransactionID, nil
}

type subscriptionResponse struct {
	Plan                  string     `json:"plan"`
	ProductID             string     `json:"product_id,omitempty"`
	ExpiresAt             *time.Time `json:"expires_at,omitempty"`
	OriginalTransactionID string     `json:"original_transaction_id,omitempty"`
}

func (a api) currentSubscription(ctx context.Context, store appStoreStore, userID uuid.UUID) (subscriptionResponse, error) {
	current, err := store.CurrentAppStoreSubscription(ctx, userID, a.now())
	if errors.Is(err, domain.ErrNotFound) {
		return subscriptionResponse{Plan: domain.PlanFree}, nil
	}
	if err != nil {
		return subscriptionResponse{}, err
	}
	expires := current.ExpiresAt
	return subscriptionResponse{Plan: current.Plan, ProductID: current.ProductID, ExpiresAt: &expires, OriginalTransactionID: current.OriginalTransactionID}, nil
}

// purchasesApple handles POST /api/v1/purchases/apple for both purchases and
// "Restore Purchases": {"signed_transactions": ["<JWS>", ...]} (1–20).
func (a api) purchasesApple(w http.ResponseWriter, r *http.Request) {
	store, ok := a.store.(appStoreStore)
	if !a.appStore.enabled() || !ok {
		writeError(w, r, http.StatusServiceUnavailable, "app_store_not_enabled")
		return
	}
	var x struct {
		SignedTransactions []string `json:"signed_transactions"`
	}
	if decode(w, r, &x) != nil || len(x.SignedTransactions) == 0 || len(x.SignedTransactions) > maxSignedTransactionsPerRequest {
		inputError(w, r)
		return
	}
	p, _ := current(r)
	now := a.now()
	applied, skipped := 0, 0
	for _, signed := range x.SignedTransactions {
		params, _, err := a.transactionParams(signed, now)
		if errors.Is(err, errTransactionSkipped) {
			skipped++
			continue
		}
		if errors.Is(err, errTransactionReplaced) {
			// Dealt with: the app may finish it.
			applied++
			continue
		}
		if err != nil {
			writeError(w, r, http.StatusBadRequest, "invalid_transaction")
			return
		}
		userID := p.id
		params.UserID = &userID
		if _, err := store.ApplyAppStoreTransaction(r.Context(), params); err != nil {
			switch {
			case errors.Is(err, domain.ErrConflict):
				writeError(w, r, http.StatusConflict, "purchase_belongs_to_another_account")
			case errors.Is(err, domain.ErrForbidden):
				writeError(w, r, http.StatusForbidden, "app_account_token_mismatch")
			default:
				domainError(w, r, err)
			}
			return
		}
		applied++
	}
	subscription, err := a.currentSubscription(r.Context(), store, p.id)
	if err != nil {
		domainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscription": subscription, "applied": applied, "skipped": skipped})
}

// subscriptionCurrent handles GET /api/v1/subscriptions/current.
func (a api) subscriptionCurrent(w http.ResponseWriter, r *http.Request) {
	store, ok := a.store.(appStoreStore)
	if !ok {
		writeError(w, r, http.StatusServiceUnavailable, "app_store_not_enabled")
		return
	}
	p, _ := current(r)
	subscription, err := a.currentSubscription(r.Context(), store, p.id)
	if err != nil {
		domainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, subscription)
}

// appStoreNotification handles App Store Server Notifications V2 at
// POST /api/v1/app-store/notifications: {"signedPayload": "<JWS>"}.
//
// Anything genuine that cannot or need not be applied (test pings, other
// environments, unknown subscriptions) is acknowledged with 200 so Apple stops
// retrying; transient failures return 500 so Apple retries.
func (a api) appStoreNotification(w http.ResponseWriter, r *http.Request) {
	store, ok := a.store.(appStoreStore)
	if !a.appStore.enabled() || !ok {
		writeError(w, r, http.StatusServiceUnavailable, "app_store_not_enabled")
		return
	}
	var x struct {
		SignedPayload string `json:"signedPayload"`
	}
	if decode(w, r, &x) != nil || x.SignedPayload == "" {
		inputError(w, r)
		return
	}
	var notification appstore.Notification
	if err := a.appStore.Verifier.Decode(x.SignedPayload, &notification); err != nil ||
		notification.NotificationUUID == "" || notification.NotificationType == "" ||
		!contains(a.appStore.BundleIDs, notification.Data.BundleID) {
		writeError(w, r, http.StatusBadRequest, "invalid_notification")
		return
	}
	now := a.now()
	record := domain.AppStoreNotificationRecord{NotificationUUID: notification.NotificationUUID, NotificationType: notification.NotificationType, Subtype: notification.Subtype, ReceivedAt: now}
	if notification.Data.SignedTransactionInfo != "" && contains(a.appStore.Environments, notification.Data.Environment) {
		params, original, err := a.transactionParams(notification.Data.SignedTransactionInfo, now)
		record.OriginalTransactionID = original
		switch {
		case errors.Is(err, errTransactionSkipped), errors.Is(err, errTransactionReplaced):
		case err != nil:
			writeError(w, r, http.StatusBadRequest, "invalid_notification")
			return
		default:
			if _, err := store.ApplyAppStoreTransaction(r.Context(), params); err != nil && !errors.Is(err, domain.ErrNotFound) {
				if a.logger != nil {
					a.logger.Warn("app store notification not applied", "type", notification.NotificationType, "request_id", RequestIDFromContext(r.Context()))
				}
				internalError(w, r, err)
				return
			}
		}
	}
	if err := store.RecordAppStoreNotification(r.Context(), record); err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
