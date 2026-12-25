package httpapi

import (
	"net/http"

	"github.com/dngmeng/cloud-api/internal/speechlang"
)

type languageEntry struct {
	Code string `json:"code"`
}

type languagesResponse struct {
	Version   string          `json:"version"`
	Languages []languageEntry `json:"languages"`
}

// publicLanguages serves GET /api/v1/languages: the speech-to-speech languages
// the Agent accepts, read from the same speechlang source as the Agent's start
// whitelist. It needs no authentication and exposes no configuration beyond
// the language codes. The zero list means the zh, en, fr, vi default.
func publicLanguages(list speechlang.List) http.HandlerFunc {
	if list.IsZero() {
		list = speechlang.Default()
	}
	codes := list.Codes()
	body := languagesResponse{Version: list.Version(), Languages: make([]languageEntry, 0, len(codes))}
	for _, code := range codes {
		body.Languages = append(body.Languages, languageEntry{Code: code})
	}
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, body)
	}
}
