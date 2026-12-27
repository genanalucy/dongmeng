package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/appstore"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

// fakeDecoder returns canned payloads keyed by the "signed" string.
type fakeDecoder map[string]any

func (f fakeDecoder) Decode(signed string, out any) error {
	payload, ok := f[signed]
	if !ok {
		return appstore.ErrInvalidSignedData
	}
	raw, _ := json.Marshal(payload)
	return json.Unmarshal(raw, out)
}

type appStoreHTTPStore struct {
	*captchaHTTPStore
	apply     func(domain.ApplyAppStoreTransactionParams) (domain.AppStoreSubscription, error)
	current   *domain.AppStoreSubscription
	applied   []domain.ApplyAppStoreTransactionParams
	recorded  []domain.AppStoreNotificationRecord
	recordErr error
}

func (s *appStoreHTTPStore) ApplyAppStoreTransaction(_ context.Context, p domain.ApplyAppStoreTransactionParams) (domain.AppStoreSubscription, error) {
	s.applied = append(s.applied, p)
	if s.apply != nil {
		return s.apply(p)
	}
	return domain.AppStoreSubscription{Plan: p.Plan, ExpiresAt: p.ExpiresAt}, nil
}

func (s *appStoreHTTPStore) CurrentAppStoreSubscription(context.Context, uuid.UUID, time.Time) (domain.AppStoreSubscription, error) {
	if s.current == nil {
		return domain.AppStoreSubscription{}, domain.ErrNotFound
	}
	return *s.current, nil
}

func (s *appStoreHTTPStore) RecordAppStoreNotification(_ context.Context, r domain.AppStoreNotificationRecord) error {
	s.recorded = append(s.recorded, r)
	return s.recordErr
}

var (
	appStoreUser    = uuid.MustParse("5b1d2c1e-8b0e-4a5d-9a4e-1f2d3c4b5a69")
	appStoreExpires = time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
)

func signedTransaction(overrides map[string]any) map[string]any {
	tx := map[string]any{
		"transactionId":         "t2",
		"originalTransactionId": "t1",
		"bundleId":              "com.livetrans.ios",
		"productId":             "com.livetrans.max.yearly",
		"type":                  appstore.TypeAutoRenewable,
		"purchaseDate":          appStoreExpires.Add(-365 * 24 * time.Hour).UnixMilli(),
		"expiresDate":           appStoreExpires.UnixMilli(),
		"appAccountToken":       appStoreUser.String(),
		"environment":           "Production",
		"signedDate":            appStoreExpires.Add(-365 * 24 * time.Hour).UnixMilli(),
	}
	for key, value := range overrides {
		if value == nil {
			delete(tx, key)
		} else {
			tx[key] = value
		}
	}
	return tx
}

func appStoreAPI(store businessStore, decoder fakeDecoder) api {
	a := appleTestAPI(store, nil)
	a.appStore = &AppStoreOptions{
		Verifier:     decoder,
		BundleIDs:    []string{"com.livetrans.ios"},
		Environments: []string{"Production"},
		Products:     map[string]string{"com.livetrans.pro.monthly": "pro", "com.livetrans.max.yearly": "max"},
	}
	return a
}

func postPurchases(t *testing.T, a api, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/purchases/apple", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request = request.WithContext(context.WithValue(request.Context(), principalKey{}, principal{id: appStoreUser, role: "user"}))
	recorder := httptest.NewRecorder()
	a.purchasesApple(recorder, request)
	return recorder
}

func TestPurchasesAppleAppliesSubscriptionsAndSkipsOthers(t *testing.T) {
	decoder := fakeDecoder{
		"max":        signedTransaction(nil),
		"consumable": signedTransaction(map[string]any{"type": "Consumable", "productId": "com.livetrans.credits.100", "originalTransactionId": "c1"}),
		"sandbox":    signedTransaction(map[string]any{"environment": "Sandbox", "originalTransactionId": "s1"}),
		"unlisted":   signedTransaction(map[string]any{"productId": "com.livetrans.unknown", "originalTransactionId": "u1"}),
	}
	current := domain.AppStoreSubscription{Plan: "max", ProductID: "com.livetrans.max.yearly", ExpiresAt: appStoreExpires, OriginalTransactionID: "t1"}
	store := &appStoreHTTPStore{captchaHTTPStore: &captchaHTTPStore{}, current: &current}
	response := postPurchases(t, appStoreAPI(store, decoder), `{"signed_transactions":["max","consumable","sandbox","unlisted"]}`)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d %s", response.Code, response.Body.String())
	}
	var body struct {
		Subscription subscriptionResponse `json:"subscription"`
		Applied      int                  `json:"applied"`
		Skipped      int                  `json:"skipped"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Applied != 1 || body.Skipped != 3 || body.Subscription.Plan != "max" || body.Subscription.ExpiresAt == nil || !body.Subscription.ExpiresAt.Equal(appStoreExpires) {
		t.Fatalf("body = %+v", body)
	}
	p := store.applied[0]
	if p.UserID == nil || *p.UserID != appStoreUser || p.AppAccountToken == nil || *p.AppAccountToken != appStoreUser ||
		p.Plan != "max" || p.OriginalTransactionID != "t1" || p.TransactionID != "t2" || !p.ExpiresAt.Equal(appStoreExpires) || p.RevokedAt != nil {
		t.Fatalf("applied params = %+v", p)
	}
}

func TestPurchasesAppleReportsFreeWithoutSubscription(t *testing.T) {
	store := &appStoreHTTPStore{captchaHTTPStore: &captchaHTTPStore{}}
	decoder := fakeDecoder{"c": signedTransaction(map[string]any{"type": "Consumable"})}
	response := postPurchases(t, appStoreAPI(store, decoder), `{"signed_transactions":["c"]}`)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"plan":"free"`) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
}

// The app only finishes a transaction that was applied, and asks again forever
// about one that was skipped.
func TestPurchasesAppleSettlesAnUpgradedTransaction(t *testing.T) {
	store := &appStoreHTTPStore{}
	w := postPurchases(t, appStoreAPI(store, fakeDecoder{"old": signedTransaction(map[string]any{"isUpgraded": true})}), `{"signed_transactions":["old"]}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"applied":1`) || len(store.applied) != 0 {
		t.Fatalf("%d %s, %d applied", w.Code, w.Body, len(store.applied))
	}
}

func TestPurchasesAppleErrors(t *testing.T) {
	decoder := fakeDecoder{
		"ok":           signedTransaction(nil),
		"wrong-bundle": signedTransaction(map[string]any{"bundleId": "com.other.app"}),
		"bad-token":    signedTransaction(map[string]any{"appAccountToken": "not-a-uuid"}),
		"no-expiry":    signedTransaction(map[string]any{"expiresDate": nil}),
	}
	storeReturning := func(err error) *appStoreHTTPStore {
		return &appStoreHTTPStore{captchaHTTPStore: &captchaHTTPStore{}, apply: func(domain.ApplyAppStoreTransactionParams) (domain.AppStoreSubscription, error) {
			return domain.AppStoreSubscription{}, err
		}}
	}
	disabled := appStoreAPI(storeReturning(nil), decoder)
	disabled.appStore = nil
	cases := []struct {
		name   string
		api    api
		body   string
		status int
		code   string
	}{
		{"not configured", disabled, `{"signed_transactions":["ok"]}`, 503, "app_store_not_enabled"},
		{"empty list", appStoreAPI(storeReturning(nil), decoder), `{"signed_transactions":[]}`, 400, ""},
		{"too many", appStoreAPI(storeReturning(nil), decoder), `{"signed_transactions":[` + strings.TrimSuffix(strings.Repeat(`"ok",`, 21), ",") + `]}`, 400, ""},
		{"forged", appStoreAPI(storeReturning(nil), decoder), `{"signed_transactions":["forged"]}`, 400, "invalid_transaction"},
		{"wrong bundle", appStoreAPI(storeReturning(nil), decoder), `{"signed_transactions":["wrong-bundle"]}`, 400, "invalid_transaction"},
		{"bad account token", appStoreAPI(storeReturning(nil), decoder), `{"signed_transactions":["bad-token"]}`, 400, "invalid_transaction"},
		{"missing expiry", appStoreAPI(storeReturning(nil), decoder), `{"signed_transactions":["no-expiry"]}`, 400, "invalid_transaction"},
		{"other account", appStoreAPI(storeReturning(domain.ErrConflict), decoder), `{"signed_transactions":["ok"]}`, 409, "purchase_belongs_to_another_account"},
		{"token mismatch", appStoreAPI(storeReturning(domain.ErrForbidden), decoder), `{"signed_transactions":["ok"]}`, 403, "app_account_token_mismatch"},
		{"store failure", appStoreAPI(storeReturning(errors.New("db down")), decoder), `{"signed_transactions":["ok"]}`, 500, "internal_error"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			response := postPurchases(t, c.api, c.body)
			if response.Code != c.status || (c.code != "" && !strings.Contains(response.Body.String(), c.code)) {
				t.Fatalf("got %d %s, want %d %s", response.Code, response.Body.String(), c.status, c.code)
			}
		})
	}
}

func postNotification(t *testing.T, a api, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/app-store/notifications", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	a.appStoreNotification(recorder, request)
	return recorder
}

func notificationPayload(kind string, transaction string, environment string) map[string]any {
	data := map[string]any{"bundleId": "com.livetrans.ios", "environment": environment}
	if transaction != "" {
		data["signedTransactionInfo"] = transaction
	}
	return map[string]any{"notificationType": kind, "notificationUUID": "uuid-" + kind, "signedDate": appStoreExpires.UnixMilli(), "data": data}
}

func TestAppStoreNotificationAppliesRenewalWithoutUser(t *testing.T) {
	revoked := appStoreExpires.Add(-24 * time.Hour)
	decoder := fakeDecoder{
		"renewal":     notificationPayload("DID_RENEW", "tx", "Production"),
		"tx":          signedTransaction(nil),
		"refund":      notificationPayload("REFUND", "refunded", "Production"),
		"refunded":    signedTransaction(map[string]any{"revocationDate": revoked.UnixMilli()}),
		"test":        notificationPayload("TEST", "", "Production"),
		"sandbox":     notificationPayload("DID_RENEW", "tx", "Sandbox"),
		"unknown":     notificationPayload("SUBSCRIBED", "tx", "Production"),
		"otherbundle": map[string]any{"notificationType": "DID_RENEW", "notificationUUID": "x", "data": map[string]any{"bundleId": "com.other"}},
	}
	store := &appStoreHTTPStore{captchaHTTPStore: &captchaHTTPStore{}}
	a := appStoreAPI(store, decoder)

	if r := postNotification(t, a, `{"signedPayload":"renewal"}`); r.Code != 200 {
		t.Fatalf("renewal = %d %s", r.Code, r.Body.String())
	}
	if len(store.applied) != 1 || store.applied[0].UserID != nil || store.applied[0].AppAccountToken == nil {
		t.Fatalf("renewal applied = %+v", store.applied)
	}
	if r := postNotification(t, a, `{"signedPayload":"refund"}`); r.Code != 200 || store.applied[1].RevokedAt == nil || !store.applied[1].RevokedAt.Equal(revoked) {
		t.Fatalf("refund = %d applied %+v", r.Code, store.applied)
	}
	// Test pings and other environments are acknowledged without applying.
	for _, payload := range []string{"test", "sandbox"} {
		if r := postNotification(t, a, `{"signedPayload":"`+payload+`"}`); r.Code != 200 || len(store.applied) != 2 {
			t.Fatalf("%s = %d applied %d", payload, r.Code, len(store.applied))
		}
	}
	if len(store.recorded) != 4 || store.recorded[0].NotificationType != "DID_RENEW" || store.recorded[0].OriginalTransactionID != "t1" {
		t.Fatalf("recorded = %+v", store.recorded)
	}
	// An unknown subscription is acknowledged so Apple stops retrying.
	store.apply = func(domain.ApplyAppStoreTransactionParams) (domain.AppStoreSubscription, error) {
		return domain.AppStoreSubscription{}, domain.ErrNotFound
	}
	if r := postNotification(t, a, `{"signedPayload":"unknown"}`); r.Code != 200 {
		t.Fatalf("unknown = %d", r.Code)
	}
	// Transient failures ask Apple to retry.
	store.apply = func(domain.ApplyAppStoreTransactionParams) (domain.AppStoreSubscription, error) {
		return domain.AppStoreSubscription{}, errors.New("db down")
	}
	if r := postNotification(t, a, `{"signedPayload":"renewal"}`); r.Code != 500 {
		t.Fatalf("transient = %d", r.Code)
	}
	for _, body := range []string{`{"signedPayload":"forged"}`, `{"signedPayload":"otherbundle"}`, `{}`} {
		if r := postNotification(t, a, body); r.Code != 400 {
			t.Fatalf("%s = %d", body, r.Code)
		}
	}
}
