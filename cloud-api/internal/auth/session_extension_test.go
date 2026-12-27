package auth

import (
	"context"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

func extensionFixture(t *testing.T) (AuthorizationService, *lifecycleSessionStore, TranslationGrant, time.Time) {
	t.Helper()
	now := time.Date(2027, time.February, 3, 3, 4, 5, 0, time.UTC)
	store := newLifecycleSessionStore(mustTrial(t, uuid.New(), now.Add(-time.Minute)))
	service := AuthorizationService{Store: store, Tokens: testIssuer(), MaxConcurrentSessions: TwoActiveTranslationSessionLimit}
	grant, err := service.CreateTranslationSession(context.Background(), store.entitlement.UserID, "test-install", now)
	if err != nil {
		t.Fatal(err)
	}
	return service, store, grant, now
}

func TestRunningTranslationOutlivesItsToken(t *testing.T) {
	service, _, grant, now := extensionFixture(t)
	ctx := context.Background()
	for at := now; at.Before(now.Add(40 * time.Minute)); at = at.Add(time.Second) {
		if _, err := service.AuthorizeTranslationSession(ctx, grant.Token, at); err != nil {
			t.Fatalf("after %v: %v", at.Sub(now), err)
		}
	}
	// The expired token still opens nothing new.
	if _, err := service.Tokens.ParseTranslationAt(grant.Token, now.Add(40*time.Minute)); err == nil {
		t.Fatal("expired token passed the strict check")
	}
	// Ending it works at any age.
	at := now.Add(40 * time.Minute)
	if err := service.EndTranslationSession(ctx, grant.Session.UserID, grant.Session.ID, at); err != nil {
		t.Fatal(err)
	}
	_, err := service.AuthorizeTranslationSession(ctx, grant.Token, at.Add(time.Second))
	if reason, _ := terminatedReason(t, err); reason != domain.TerminationEnded {
		t.Fatalf("after ending: %v", err)
	}
}

func TestTranslationWithoutChecksExpires(t *testing.T) {
	service, _, grant, now := extensionFixture(t)
	last := now.Add(4 * time.Minute)
	if _, err := service.AuthorizeTranslationSession(context.Background(), grant.Token, last); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, err := service.AuthorizeTranslationSession(context.Background(), grant.Token, last.Add(DefaultTranslationSessionTTL))
		if reason, _ := terminatedReason(t, err); reason != domain.TerminationExpired {
			t.Fatalf("a silent session = %v", err)
		}
	}
}

func TestExtensionStopsWithTheEntitlement(t *testing.T) {
	service, store, grant, now := extensionFixture(t)
	end := now.Add(7 * time.Minute)
	store.entitlement.ExpiresAt = end
	for at := now; at.Before(end); at = at.Add(time.Second) {
		if _, err := service.AuthorizeTranslationSession(context.Background(), grant.Token, at); err != nil {
			t.Fatalf("after %v: %v", at.Sub(now), err)
		}
	}
	if _, err := service.AuthorizeTranslationSession(context.Background(), grant.Token, end); err == nil {
		t.Fatal("translation went on after the plan ended")
	}
}

func TestExpiredRunningTokenMustStillBeGenuine(t *testing.T) {
	service, _, grant, now := extensionFixture(t)
	forged := service.Tokens
	forged.SessionSecret = []byte("another-session-secret-of-at-least-32-bytes")
	token, err := forged.TranslationTokenForInstall(grant.Session.ID, grant.Session.EntitlementID, grant.Session.UserID, grant.Session.JTI, "test-install", time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{token, "", "a.b.c", grant.Token + "x"} {
		if _, err := service.Tokens.ParseRunningTranslationAt(value, now.Add(2*time.Minute)); err == nil {
			t.Fatalf("accepted %.12q", value)
		}
	}
	if _, err := service.Tokens.ParseRunningTranslationAt(grant.Token, now.Add(-time.Minute)); err == nil {
		t.Fatal("accepted a token before it was issued")
	}
}
