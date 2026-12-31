// Package ast defines the boundary to the Volcengine AST protocol.
package ast

import (
	"context"
	"errors"
)

var (
	ErrCodecUnavailable    = errors.New("AST_CODEC_UNAVAILABLE")
	ErrProviderUnavailable = errors.New("TRANSLATION_PROVIDER_UNAVAILABLE")
)

type logIDError interface {
	LogID() string
}

// ErrorLogID returns a safe upstream request identifier without exposing the
// underlying request headers or credentials.
func ErrorLogID(err error) string {
	var withLogID logIDError
	if errors.As(err, &withLogID) {
		return withLogID.LogID()
	}
	return ""
}

// What a client wants to get back.
const (
	ModeSpeech    = "s2s" // subtitles and the spoken translation
	ModeSubtitles = "s2t" // subtitles only
)

// StartRequest is the validated Browser-to-Agent session configuration.
type StartRequest struct {
	SessionID              string
	Mode                   string
	SourceLanguage         string
	TargetLanguage         string
	TargetAudioFormat      string
	TargetAudioRate        int
	Provider               string
	CandidateLanguages     []string
	Voice                  string
	SupportsCompletedTurns bool
}

// Client starts an AST session. A production codec is deliberately absent until
// official Volcengine AST protobuf definitions are integrated.
type Client interface {
	Start(context.Context, StartRequest, EventSink) (Session, error)
}

// Session accepts ordered audio and an idempotent finish request.
type Session interface {
	SendAudio(context.Context, []byte) error
	Finish(context.Context) error
	Close() error
}

// Usage is what a session cost at the provider, in the provider's own units.
type Usage struct {
	Connections                                  int
	AudioInTokens, AudioOutTokens, TextOutTokens int64
}

// UsageReporter is a Session whose provider tells what it used.
type UsageReporter interface {
	Usage() Usage
}

// EventSink accepts events to be serialized to a browser by the server.
type EventSink interface {
	Emit(Event)
}

// Event is a browser-safe AST outcome. Binary carries TTS PCM and is never
// JSON-serialized. Details must never include credentials.
type Event struct {
	Type     string `json:"type"`
	Code     string `json:"code,omitempty"`
	Message  string `json:"message,omitempty"`
	LogID    string `json:"logId,omitempty"`
	Language string `json:"language,omitempty"`
	// SegmentID and TargetLanguage bind continuous-provider final text and PCM
	// to one logical face-to-face turn. Empty values retain legacy compatibility.
	SegmentID      int64  `json:"segmentId,omitempty"`
	TargetLanguage string `json:"targetLanguage,omitempty"`
	Binary         []byte `json:"-"`
	// ReplyID groups the text and the voice of one translated sentence, when
	// the provider names it. It stays inside the agent.
	ReplyID        string `json:"-"`
	UpstreamStatus int32  `json:"-"`
	// UpstreamCode is the provider's own error code, for the log only.
	UpstreamCode   string `json:"-"`
	CompletionID   string `json:"completionId,omitempty"`
	SourceText     string `json:"sourceText,omitempty"`
	TranslatedText string `json:"translatedText,omitempty"`
}

// UnavailableClient is the explicit safe default. It never claims the AST
// session is ready and never creates or guesses protobuf messages.
type UnavailableClient struct{}

func (UnavailableClient) Start(context.Context, StartRequest, EventSink) (Session, error) {
	return nil, ErrCodecUnavailable
}
