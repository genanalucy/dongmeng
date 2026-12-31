package httpapi

import (
	"errors"
	"net/http"

	"github.com/dngmeng/cloud-api/internal/domain"
)

// feedbackBodyLimit leaves room for JSON escaping around the text limits.
const feedbackBodyLimit = 256 << 10

// feedback files one message from the "report a problem" screen. Neither the
// message nor the diagnostics are ever logged.
func (a api) feedback(w http.ResponseWriter, r *http.Request) {
	var x struct {
		ID          string `json:"id"`
		Message     string `json:"message"`
		Diagnostics string `json:"diagnostics"`
	}
	if decodeLimit(w, r, &x, feedbackBodyLimit) != nil {
		inputError(w, r)
		return
	}
	id, ok := strictUUID(x.ID)
	if !ok {
		inputError(w, r)
		return
	}
	p, _ := current(r)
	message := domain.FeedbackMessage{ID: id, UserID: p.id, Message: x.Message, Diagnostics: x.Diagnostics, CreatedAt: a.now().UTC()}
	if device, ok := requestDevice(r); ok {
		message.Platform, message.AppVersion = device.Platform, device.AppVersion
	}
	if err := message.Normalize(); err != nil {
		inputError(w, r)
		return
	}
	if err := a.store.CreateFeedbackMessage(r.Context(), message); err != nil {
		if errors.Is(err, domain.ErrRateLimited) {
			writeRateLimited(w, r, err)
			return
		}
		domainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (a api) feedbackAdmin(w http.ResponseWriter, r *http.Request) {
	limit, offset := page(r)
	messages, err := a.store.ListFeedbackMessages(r.Context(), limit, offset)
	if err != nil {
		domainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"feedback": messages})
}

// accountStorage reports what the account keeps in the cloud and how much
// fits. A part this deployment does not offer is null.
func (a api) accountStorage(w http.ResponseWriter, r *http.Request) {
	p, _ := current(r)
	used, err := a.store.AccountStorage(r.Context(), p.id)
	if err != nil {
		domainError(w, r, err)
		return
	}
	body := map[string]any{"history": nil, "recordings": nil}
	if a.historyCipher != nil {
		body["history"] = map[string]any{
			"sessions": used.HistorySessions, "sessions_limit": domain.HistoryMaxLiveSessions,
			"turns": used.HistoryTurns, "turns_limit": domain.HistoryMaxLiveTurns,
		}
	}
	if a.recordingUserMaxBytes > 0 {
		body["recordings"] = map[string]any{
			"count": used.Recordings, "count_limit": domain.RecordingMaxLive,
			"bytes": used.RecordingBytes, "bytes_limit": a.recordingUserMaxBytes,
		}
	}
	writeJSON(w, http.StatusOK, body)
}
