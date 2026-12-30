package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

type refreshStoreStub struct {
	tokens map[string]domain.RefreshToken
}

type refreshStoreOverride struct {
	*refreshStoreStub
	mutate func(*domain.RefreshToken, *domain.RefreshToken)
	err    error
}

func (s refreshStoreOverride) RotateRefreshToken(ctx context.Context, oldHash, newHash []byte, now, expiresAt time.Time) (domain.RefreshToken, domain.RefreshToken, error) {
	old, next, err := s.refreshStoreStub.RotateRefreshToken(ctx, oldHash, newHash, now, expiresAt)
	if err != nil {
		return old, next, err
	}
	if s.mutate != nil {
		s.mutate(&old, &next)
	}
	if s.err != nil {
		return old, next, s.err
	}
	return old, next, nil
}

func newRefreshStoreStub() *refreshStoreStub {
	return &refreshStoreStub{tokens: make(map[string]domain.RefreshToken)}
}

func (s *refreshStoreStub) CreateRefreshToken(_ context.Context, params domain.CreateRefreshParams) (domain.RefreshToken, error) {
	token := domain.RefreshToken{
		ID:        uuid.New(),
		UserID:    params.UserID,
		FamilyID:  params.FamilyID,
		TokenHash: append([]byte(nil), params.Hash...),
		ExpiresAt: params.ExpiresAt,
	}
	s.tokens[string(params.Hash)] = token
	return token, nil
}

func (s *refreshStoreStub) RotateRefreshToken(_ context.Context, oldHash, newHash []byte, now, expiresAt time.Time) (domain.RefreshToken, domain.RefreshToken, error) {
	old, ok := s.tokens[string(oldHash)]
	if !ok {
		return domain.RefreshToken{}, domain.RefreshToken{}, domain.ErrUnauthorized
	}
	var unused *domain.RefreshToken
	if old.ReplacedByID != nil {
		for _, token := range s.tokens {
			if token.ID == *old.ReplacedByID && old.RetryableAt(now, token) {
				unused = &token
				break
			}
		}
	}
	if old.RevokedAt != nil && unused == nil {
		for hash, token := range s.tokens {
			if token.FamilyID == old.FamilyID {
				if token.RevokedAt == nil {
					revokedAt := now
					token.RevokedAt = &revokedAt
				}
				s.tokens[hash] = token
			}
		}
		return domain.RefreshToken{}, domain.RefreshToken{}, domain.ErrUnauthorized
	}
	if unused == nil && !old.ActiveAt(now) {
		return domain.RefreshToken{}, domain.RefreshToken{}, domain.ErrUnauthorized
	}
	next := domain.RefreshToken{
		ID:        uuid.New(),
		UserID:    old.UserID,
		FamilyID:  old.FamilyID,
		TokenHash: append([]byte(nil), newHash...),
		ExpiresAt: expiresAt,
	}
	revokedAt := now
	if unused != nil {
		unused.RevokedAt = &revokedAt
		s.tokens[string(unused.TokenHash)] = *unused
	} else {
		old.RevokedAt = &revokedAt
	}
	old.ReplacedByID = &next.ID
	s.tokens[string(oldHash)] = old
	s.tokens[string(newHash)] = next
	return old, next, nil
}

func (s *refreshStoreStub) RevokeRefreshToken(_ context.Context, hash []byte, now time.Time) error {
	token, ok := s.tokens[string(hash)]
	if !ok {
		return domain.ErrNotFound
	}
	if token.RevokedAt == nil {
		token.RevokedAt = &now
		s.tokens[string(hash)] = token
	}
	return nil
}

func TestRefreshManagerIssueRotateAndRevoke(t *testing.T) {
	ctx := context.Background()
	store := newRefreshStoreStub()
	manager := RefreshManager{Store: store}
	now := time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)
	userID := uuid.New()

	issued, err := manager.Issue(ctx, userID, 30*24*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if issued.Plaintext == "" || !issued.Token.Valid() || !SecretHashEqual(issued.Token.TokenHash, HashSecret(issued.Plaintext)) {
		t.Fatalf("invalid issued token: %+v", issued.Token)
	}

	rotated, err := manager.Rotate(ctx, issued.Plaintext, 30*24*time.Hour, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if rotated.Plaintext == issued.Plaintext || rotated.Token.FamilyID != issued.Token.FamilyID || !SecretHashEqual(rotated.Token.TokenHash, HashSecret(rotated.Plaintext)) {
		t.Fatalf("invalid rotated token: %+v", rotated.Token)
	}
	// Within the window this would be a retry; see the test below.
	reused := now.Add(time.Hour + domain.RefreshRetryWindow + time.Hour)
	if _, err := manager.Rotate(ctx, issued.Plaintext, 30*24*time.Hour, reused); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("rotated token reuse error = %v", err)
	}
	if store.tokens[string(HashSecret(rotated.Plaintext))].ActiveAt(reused) {
		t.Fatal("rotated token reuse did not revoke the family")
	}
}

// The network can drop the answer after the server committed the rotation. The
// app then only has the old token, and retrying must not sign the user out.
func TestRefreshManagerRetriesALostAnswer(t *testing.T) {
	ctx := context.Background()
	const ttl = 30 * 24 * time.Hour
	now := time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)
	start := func(t *testing.T) (*refreshStoreStub, RefreshManager, RefreshIssue, RefreshIssue) {
		t.Helper()
		store := newRefreshStoreStub()
		manager := RefreshManager{Store: store}
		first, err := manager.Issue(ctx, uuid.New(), ttl, now)
		if err != nil {
			t.Fatal(err)
		}
		lost, err := manager.Rotate(ctx, first.Plaintext, ttl, now)
		if err != nil {
			t.Fatal(err)
		}
		return store, manager, first, lost
	}
	active := func(store *refreshStoreStub, issue RefreshIssue, at time.Time) bool {
		return store.tokens[string(HashSecret(issue.Plaintext))].ActiveAt(at)
	}

	t.Run("retry works, twice, and only the latest answer stays valid", func(t *testing.T) {
		store, manager, first, lost := start(t)
		second, err := manager.Rotate(ctx, first.Plaintext, ttl, now.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		third, err := manager.Rotate(ctx, first.Plaintext, ttl, now.Add(2*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		at := now.Add(3 * time.Minute)
		if active(store, lost, at) || active(store, second, at) || !active(store, third, at) {
			t.Fatal("want exactly the latest replacement active")
		}
		if _, err := manager.Rotate(ctx, third.Plaintext, ttl, at); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("reopening the app hours later still works", func(t *testing.T) {
		for _, later := range []time.Duration{5 * time.Hour, 24 * time.Hour} {
			_, manager, first, _ := start(t)
			if _, err := manager.Rotate(ctx, first.Plaintext, ttl, now.Add(later)); err != nil {
				t.Fatalf("retry after %s = %v", later, err)
			}
		}
	})
	t.Run("the superseded answer is a replay", func(t *testing.T) {
		store, manager, first, lost := start(t)
		retried, err := manager.Rotate(ctx, first.Plaintext, ttl, now.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		at := now.Add(2 * time.Minute)
		if _, err := manager.Rotate(ctx, lost.Plaintext, ttl, at); !errors.Is(err, domain.ErrUnauthorized) {
			t.Fatalf("superseded token error = %v", err)
		}
		if active(store, retried, at) {
			t.Fatal("two holders of one lineage did not revoke the family")
		}
	})
	t.Run("a used replacement ends the retry", func(t *testing.T) {
		store, manager, first, received := start(t)
		current, err := manager.Rotate(ctx, received.Plaintext, ttl, now.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		at := now.Add(2 * time.Minute)
		if _, err := manager.Rotate(ctx, first.Plaintext, ttl, at); !errors.Is(err, domain.ErrUnauthorized) {
			t.Fatalf("replay error = %v", err)
		}
		if active(store, current, at) {
			t.Fatal("replay did not revoke the family")
		}
	})
	t.Run("signing out ends the retry", func(t *testing.T) {
		_, manager, first, received := start(t)
		if err := manager.Revoke(ctx, received.Plaintext, now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if _, err := manager.Rotate(ctx, first.Plaintext, ttl, now.Add(2*time.Minute)); !errors.Is(err, domain.ErrUnauthorized) {
			t.Fatalf("retry after sign-out error = %v", err)
		}
	})
	t.Run("too late", func(t *testing.T) {
		_, manager, first, _ := start(t)
		at := now.Add(domain.RefreshRetryWindow + time.Second)
		if _, err := manager.Rotate(ctx, first.Plaintext, ttl, at); !errors.Is(err, domain.ErrUnauthorized) {
			t.Fatalf("late retry error = %v", err)
		}
	})
}

func TestRefreshManagerRevokesCurrentToken(t *testing.T) {
	ctx := context.Background()
	store := newRefreshStoreStub()
	manager := RefreshManager{Store: store}
	now := time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)
	issued, err := manager.Issue(ctx, uuid.New(), time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Revoke(ctx, issued.Plaintext, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if store.tokens[string(HashSecret(issued.Plaintext))].ActiveAt(now.Add(2 * time.Minute)) {
		t.Fatal("revoked token remains active")
	}
}

func TestRefreshManagerRejectsInvalidArguments(t *testing.T) {
	manager := RefreshManager{Store: newRefreshStoreStub()}
	now := time.Now()

	if _, err := manager.Issue(context.Background(), uuid.Nil, time.Hour, now); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("nil user error = %v", err)
	}
	if _, err := manager.Rotate(context.Background(), " short ", time.Hour, now); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("invalid token error = %v", err)
	}
	if err := (RefreshManager{}).Revoke(context.Background(), stringsOfLength(43), now); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("nil store error = %v", err)
	}
}

// The store ends an administrator's sign-in sooner than asked. Only that exact
// time is accepted, not any other shorter one.
func TestRefreshManagerAcceptsOnlyTheAdministratorLimit(t *testing.T) {
	now := time.Date(2026, 12, 31, 1, 2, 3, 0, time.UTC)
	for _, test := range []struct {
		lasts time.Duration
		valid bool
	}{
		{domain.RefreshTTL, true},
		{domain.AdminRefreshTTL, true},
		{domain.AdminRefreshTTL - time.Second, false},
		{domain.AdminRefreshTTL + time.Second, false},
		{domain.RefreshTTL + time.Second, false},
	} {
		store := refreshStoreOverride{refreshStoreStub: newRefreshStoreStub(), mutate: func(_, next *domain.RefreshToken) { next.ExpiresAt = now.Add(test.lasts) }}
		manager := RefreshManager{Store: store}
		issued, err := manager.Issue(context.Background(), uuid.New(), domain.RefreshTTL, now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := manager.Rotate(context.Background(), issued.Plaintext, domain.RefreshTTL, now); (err == nil) != test.valid {
			t.Errorf("replacement lasting %s: error = %v, want valid %v", test.lasts, err, test.valid)
		}
	}
}

func TestRefreshManagerFailsClosedOnInvalidRotationResult(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*domain.RefreshToken, *domain.RefreshToken)
	}{
		{name: "old hash mismatch", mutate: func(old, _ *domain.RefreshToken) { old.TokenHash = HashSecret("other-old") }},
		{name: "same token id", mutate: func(old, next *domain.RefreshToken) { next.ID = old.ID }},
		{name: "revoked without replacement link", mutate: func(old, _ *domain.RefreshToken) { old.ReplacedByID = nil }},
		{name: "replacement link without revocation", mutate: func(old, _ *domain.RefreshToken) { old.RevokedAt = nil }},
		{name: "replacement link mismatch", mutate: func(old, _ *domain.RefreshToken) { replacementID := uuid.New(); old.ReplacedByID = &replacementID }},
		{name: "revocation time mismatch", mutate: func(old, _ *domain.RefreshToken) {
			revokedAt := old.RevokedAt.Add(-domain.RefreshRetryWindow - time.Hour)
			old.RevokedAt = &revokedAt
		}},
		{name: "user mismatch", mutate: func(_ *domain.RefreshToken, next *domain.RefreshToken) { next.UserID = uuid.New() }},
		{name: "family mismatch", mutate: func(_ *domain.RefreshToken, next *domain.RefreshToken) { next.FamilyID = uuid.New() }},
		{name: "new hash mismatch", mutate: func(_ *domain.RefreshToken, next *domain.RefreshToken) { next.TokenHash = HashSecret("other-new") }},
		{name: "wrong expiry", mutate: func(_ *domain.RefreshToken, next *domain.RefreshToken) {
			next.ExpiresAt = next.ExpiresAt.Add(time.Second)
		}},
		{name: "replacement already revoked", mutate: func(_ *domain.RefreshToken, next *domain.RefreshToken) {
			revokedAt := next.ExpiresAt.Add(-time.Minute)
			next.RevokedAt = &revokedAt
		}},
		{name: "replacement already replaced", mutate: func(_ *domain.RefreshToken, next *domain.RefreshToken) {
			replacementID := uuid.New()
			next.ReplacedByID = &replacementID
		}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			store := refreshStoreOverride{refreshStoreStub: newRefreshStoreStub(), mutate: test.mutate}
			manager := RefreshManager{Store: store}
			now := time.Date(2026, 10, 1, 2, 3, 4, 0, time.UTC)
			issued, err := manager.Issue(ctx, uuid.New(), time.Hour, now)
			if err != nil {
				t.Fatal(err)
			}

			rotated, err := manager.Rotate(ctx, issued.Plaintext, time.Hour, now.Add(time.Minute))
			if !errors.Is(err, domain.ErrUnauthorized) {
				t.Fatalf("invalid rotation error = %v", err)
			}
			assertEmptyRefreshIssue(t, rotated)
			assertNoActiveReplacement(t, store.tokens, issued.Token.TokenHash, now.Add(time.Minute))
		})
	}
}

func TestRefreshManagerNeverReturnsReplacementOnStoreError(t *testing.T) {
	ctx := context.Background()
	store := refreshStoreOverride{refreshStoreStub: newRefreshStoreStub(), err: domain.ErrUnauthorized}
	manager := RefreshManager{Store: store}
	now := time.Date(2026, 10, 2, 3, 4, 5, 0, time.UTC)
	issued, err := manager.Issue(ctx, uuid.New(), time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}

	rotated, err := manager.Rotate(ctx, issued.Plaintext, time.Hour, now.Add(time.Minute))
	if !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("store error = %v", err)
	}
	assertEmptyRefreshIssue(t, rotated)
}

func assertNoActiveReplacement(t *testing.T, tokens map[string]domain.RefreshToken, originalHash []byte, now time.Time) {
	t.Helper()
	for _, token := range tokens {
		if SecretHashEqual(token.TokenHash, originalHash) {
			continue
		}
		if token.ActiveAt(now) {
			t.Fatalf("failed rotation left an active replacement: %+v", token)
		}
	}
}

func assertEmptyRefreshIssue(t *testing.T, issue RefreshIssue) {
	t.Helper()
	if issue.Plaintext != "" || issue.Token.ID != uuid.Nil || issue.Token.TokenHash != nil {
		t.Fatalf("replacement leaked on failed rotation: %+v", issue)
	}
}

func stringsOfLength(length int) string {
	value := make([]byte, length)
	for i := range value {
		value[i] = 'x'
	}
	return string(value)
}
