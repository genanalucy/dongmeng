//go:build integration

package integration_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

func TestTranslationPreferencesLifecycle(t *testing.T) {
	f := newSignInFixture(t)
	name := uniqueUsername("prefs")
	user, other := f.user(name), f.user(uniqueUsername("other"))
	if _, err := f.db.TranslationPreferences(f.ctx, user); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("nothing saved = %v", err)
	}
	read := func(owner uuid.UUID, want domain.TranslationPreferences) {
		t.Helper()
		got, err := f.db.TranslationPreferences(f.ctx, owner)
		if err != nil || !got.UpdatedAt.Equal(want.UpdatedAt) || got.UpdatedAt.Location() != time.UTC {
			t.Fatalf("read %+v, %v, want %+v", got, err, want)
		}
		got.UpdatedAt = want.UpdatedAt
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("read %+v, want %+v", got, want)
		}
	}
	first := domain.TranslationPreferences{StartMode: domain.StartModeSolo, UpdatedAt: f.now.Truncate(time.Microsecond), LanguagePairs: []domain.LanguagePair{{SourceLanguage: "zh", TargetLanguage: "en"}, {SourceLanguage: "zh", TargetLanguage: "ja"}, {SourceLanguage: "zh", TargetLanguage: "pt-BR"}}}
	for _, owner := range []uuid.UUID{user, user, other} { // the second is a retry
		if err := f.db.SaveTranslationPreferences(f.ctx, owner, first, nil); err != nil {
			t.Fatal(err)
		}
	}
	read(user, first)

	// Another default, one card fewer, another mode: all of it is replaced.
	second := domain.TranslationPreferences{StartMode: domain.StartModeFaceToFace, UpdatedAt: first.UpdatedAt.Add(time.Minute), LanguagePairs: []domain.LanguagePair{first.LanguagePairs[1], first.LanguagePairs[0]}}
	if err := f.db.SaveTranslationPreferences(f.ctx, user, second, &first.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	read(user, second)

	// A device that still shows the first ones is told, and changes nothing.
	if err := f.db.SaveTranslationPreferences(f.ctx, user, first, &first.UpdatedAt); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("saved over another device = %v", err)
	}
	if err := f.db.SaveTranslationPreferences(f.ctx, f.user(uniqueUsername("third")), first, &first.UpdatedAt); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("a base without anything saved = %v", err)
	}
	read(user, second)
	read(other, first)
	if err := f.db.SaveTranslationPreferences(f.ctx, user, domain.TranslationPreferences{StartMode: domain.StartModeSolo, UpdatedAt: f.now}, nil); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("no pairs = %v", err)
	}
	read(user, second)
	for _, statement := range []string{
		`UPDATE translation_preferences SET start_mode='other' WHERE user_id=$1`,
		`UPDATE translation_preferences SET language_pairs='[]' WHERE user_id=$1`,
		`UPDATE translation_preferences SET language_pairs='{}' WHERE user_id=$1`,
	} {
		if _, err := f.raw.Exec(f.ctx, statement, user); err == nil {
			t.Fatalf("the database accepted %s", statement)
		}
	}

	// Deleting the account takes them along, and nothing follows.
	if err := f.db.DeleteAccount(f.ctx, domain.DeleteAccountParams{UserID: user, Username: name, Now: f.now}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.TranslationPreferences(f.ctx, user); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("after deletion = %v", err)
	}
	if err := f.db.SaveTranslationPreferences(f.ctx, user, first, nil); !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("saved after deletion = %v", err)
	}
	read(other, first)
}
