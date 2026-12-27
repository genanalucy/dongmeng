package httpapi

import (
	"errors"
	"net/http"

	"github.com/dngmeng/cloud-api/internal/domain"
)

// preferencesBodyLimit is far above 50 pairs of 16-character codes.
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
	}
	if decodeLimit(w, r, &x, preferencesBodyLimit) != nil {
		inputError(w, r)
		return
	}
	saved := domain.TranslationPreferences{StartMode: x.StartMode, LanguagePairs: x.LanguagePairs, UpdatedAt: a.now().UTC()}
	if saved.Validate() != nil {
		inputError(w, r)
		return
	}
	p, _ := current(r)
	if err := a.store.SaveTranslationPreferences(r.Context(), p.id, saved); err != nil {
		domainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"preferences": saved})
}
