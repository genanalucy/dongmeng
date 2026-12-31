package domain

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	FeedbackMaxCharacters       = 2000
	FeedbackMaxDiagnosticsBytes = 32 << 10
	FeedbackPerDay              = 10
	// FeedbackRetention bounds how long messages are kept: diagnostics may
	// quote what was translated.
	FeedbackRetention = 180 * 24 * time.Hour
)

// FeedbackMessage is one report from the "report a problem" screen. ID is
// chosen by the client and makes a retry safe.
type FeedbackMessage struct {
	ID          uuid.UUID `json:"id"`
	UserID      uuid.UUID `json:"user_id"`
	Username    string    `json:"username,omitempty"`
	Message     string    `json:"message"`
	Diagnostics string    `json:"diagnostics,omitempty"`
	Platform    string    `json:"platform,omitempty"`
	AppVersion  string    `json:"app_version,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// Normalize trims the message and refuses anything PostgreSQL or the limits
// would refuse.
func (m *FeedbackMessage) Normalize() error {
	m.Message = strings.TrimSpace(m.Message)
	if m.ID == uuid.Nil || m.UserID == uuid.Nil || m.Message == "" || utf8.RuneCountInString(m.Message) > FeedbackMaxCharacters || len(m.Diagnostics) > FeedbackMaxDiagnosticsBytes {
		return ErrInvalid
	}
	for _, text := range []string{m.Message, m.Diagnostics} {
		if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			return ErrInvalid
		}
	}
	return nil
}

type FeedbackStore interface {
	// CreateFeedbackMessage files one message. The same id from the same user
	// is a no-op; more than FeedbackPerDay in 24 hours is a RateLimitedError.
	CreateFeedbackMessage(context.Context, FeedbackMessage) error
	ListFeedbackMessages(ctx context.Context, limit, offset int) ([]FeedbackMessage, error)
}

// AccountStorage is what an account keeps in the cloud.
type AccountStorage struct {
	HistorySessions int
	HistoryTurns    int
	Recordings      int
	RecordingBytes  int64
}

type AccountStorageStore interface {
	AccountStorage(context.Context, uuid.UUID) (AccountStorage, error)
}
