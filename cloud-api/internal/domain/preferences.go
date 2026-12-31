package domain

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// MaxPreferredLanguagePairs bounds the saved pairs of one account: three rows
// of four on the home screen. The table allows more, so that raising it needs
// no migration.
const MaxPreferredLanguagePairs = 12

// The modes the app can open in, named like the kinds of history sessions.
const (
	StartModeSolo       = "solo"
	StartModeFaceToFace = "face_to_face"
)

// LanguagePair is one saved card: the user's own language and the other one.
type LanguagePair struct {
	SourceLanguage string `json:"source_language"`
	TargetLanguage string `json:"target_language"`
}

// TranslationPreferences is what a user chose on the "customize" screen. The
// first pair is the default one.
type TranslationPreferences struct {
	StartMode     string         `json:"start_mode"`
	LanguagePairs []LanguagePair `json:"language_pairs"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

// Validate checks the form only: which languages can be translated is up to
// the deployment, and a saved pair must outlive a change of that list. A pair
// and its reverse are the same card.
func (p TranslationPreferences) Validate() error {
	if p.StartMode != StartModeSolo && p.StartMode != StartModeFaceToFace {
		return ErrInvalid
	}
	if len(p.LanguagePairs) == 0 || len(p.LanguagePairs) > MaxPreferredLanguagePairs {
		return ErrInvalid
	}
	seen := make(map[LanguagePair]bool, len(p.LanguagePairs))
	for _, pair := range p.LanguagePairs {
		source, target, err := ParseSessionLanguages(pair.SourceLanguage, pair.TargetLanguage)
		if err != nil || source == "" || source == target || seen[pair] {
			return ErrInvalid
		}
		seen[pair] = true
		seen[LanguagePair{SourceLanguage: target, TargetLanguage: source}] = true
	}
	return nil
}

type PreferencesStore interface {
	// TranslationPreferences returns ErrNotFound until something was saved.
	TranslationPreferences(context.Context, uuid.UUID) (TranslationPreferences, error)
	// SaveTranslationPreferences replaces all of them. With a base, the
	// UpdatedAt the change was made from, it returns ErrConflict when another
	// device saved in between; without one the last save wins.
	SaveTranslationPreferences(ctx context.Context, user uuid.UUID, x TranslationPreferences, base *time.Time) error
}
