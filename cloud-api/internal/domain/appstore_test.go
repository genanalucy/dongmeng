package domain

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSubscriptionEntitlementIsValidForAnyPositivePeriod(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	e := Entitlement{ID: uuid.New(), UserID: uuid.New(), Kind: string(EntitlementSubscription), StartsAt: start, ExpiresAt: start.Add(31 * 24 * time.Hour)}
	if !e.Valid() || !e.ActiveAt(start.Add(time.Hour)) {
		t.Fatal("monthly subscription entitlement rejected")
	}
	e.ExpiresAt = start
	if e.Valid() {
		t.Fatal("empty subscription period accepted")
	}
}

func TestApplyAppStoreTransactionParamsValid(t *testing.T) {
	now := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	base := ApplyAppStoreTransactionParams{TransactionID: "2", OriginalTransactionID: "1", ProductID: "p", Plan: PlanPro, Environment: "Production", PurchasedAt: now, ExpiresAt: now.Add(time.Hour), Now: now}
	if !base.Valid() {
		t.Fatal("valid params rejected")
	}
	for name, mutate := range map[string]func(*ApplyAppStoreTransactionParams){
		"free plan":     func(p *ApplyAppStoreTransactionParams) { p.Plan = PlanFree },
		"no original":   func(p *ApplyAppStoreTransactionParams) { p.OriginalTransactionID = "" },
		"no expiry":     func(p *ApplyAppStoreTransactionParams) { p.ExpiresAt = time.Time{} },
		"expiry before": func(p *ApplyAppStoreTransactionParams) { p.ExpiresAt = now.Add(-time.Hour) },
		"no now":        func(p *ApplyAppStoreTransactionParams) { p.Now = time.Time{} },
	} {
		p := base
		mutate(&p)
		if p.Valid() {
			t.Fatalf("%s accepted", name)
		}
	}
}
