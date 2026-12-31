package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/dngmeng/cloud-api/internal/domain"
)

// preferencesBodyLimit is far above the most pairs of 16-character codes.
const preferencesBodyLimit = 16 << 10

func (a api) preferences(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	saved, err := a.store.TranslationPreferences(r.Context(), p.id)
	if errors.Is(err, domain.ErrNotFound) {
		// Nothing saved yet: the app keeps what it has.
		writeJSON(w, http.StatusOK, map[string]any{"preferences": nil})
		return
	}
	if err != nil {
		domainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"preferences": saved})
}

func (a api) savePreferences(w http.ResponseWriter, r *http.Request) {
	var x struct {
		StartMode     string                `json:"start_mode"`
		LanguagePairs []domain.LanguagePair `json:"language_pairs"`
		BaseUpdatedAt *time.Time            `json:"base_updated_at"`
	}
	if decodeLimit(w, r, &x, preferencesBodyLimit) != nil {
		inputError(w, r)
		return
	}
	// As precise as the database, so that this answer and a later read agree.
	saved := domain.TranslationPreferences{StartMode: x.StartMode, LanguagePairs: x.LanguagePairs, UpdatedAt: a.now().UTC().Truncate(time.Microsecond)}
	if saved.Validate() != nil {
		inputError(w, r)
		return
	}
	p, _ := current(r)
	if err := a.store.SaveTranslationPreferences(r.Context(), p.id, saved, x.BaseUpdatedAt); err != nil {
		domainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"preferences": saved})
}
