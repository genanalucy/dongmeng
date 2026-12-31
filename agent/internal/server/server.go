// Package server implements the loopback HTTP and Browser WebSocket boundary.
package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"translator-agent/internal/ast"
	"translator-agent/internal/cloudauth"
	"translator-agent/internal/sessionauth"
	"translator-agent/internal/speechlang"
)

const (
	DefaultAddress = "127.0.0.1:18765"
	PCMFrameBytes  = 2560
	QueueCapacity  = 50

	// pcmFrameMilliseconds is the speech in one frame: 1280 samples at 16 kHz.
	pcmFrameMilliseconds = 80

	// defaultQueueWait is how long a full audio queue may hold up reading.
	defaultQueueWait = 5 * time.Second

	// SessionSubprotocol is the only protocol negotiated when session
	// authorization is enabled. The credential protocol is never echoed.
	SessionSubprotocol         = "translation.v1"
	SessionTokenProtocolPrefix = "translation.jwt."
	maxSessionTokenBytes       = 4096

	// Governance protocol error codes. A replacement, a used-up allowance and
	// a disabled account each have their own code, because the user must act
	// differently on each; every other safe terminal state shares the generic
	// TRANSLATION_SESSION_ENDED code so the vocabulary cannot leak lifecycle
	// detail. TRANSLATION_AUTH_UNAVAILABLE reports fail-closed termination
	// after the Cloud stayed unreachable past the tolerated window.
	SessionReplacedCode = "TRANSLATION_SESSION_REPLACED"
	SessionEndedCode    = "TRANSLATION_SESSION_ENDED"
	QuotaExhaustedCode  = "QUOTA_EXHAUSTED"
	AccountDisabledCode = "ACCOUNT_DISABLED"
	AuthUnavailableCode = "TRANSLATION_AUTH_UNAVAILABLE"

	// defaultReauthInterval/Timeout/Tolerance mirror the documented config
	// defaults; the interval must never exceed one second so a replacement or
	// termination decision reaches live connections well inside five seconds.
	defaultGovernanceInterval  = time.Second
	defaultGovernanceTimeout   = 750 * time.Millisecond
	defaultGovernanceTolerance = 2 * time.Second
	// connectionDrainBudget bounds how long connection teardown waits for the
	// serialized writer to flush a terminal event before the socket is closed
	// regardless, keeping total termination inside the five-second deadline.
	connectionDrainBudget = 500 * time.Millisecond

	sessionReplacedMessage = "translation session was replaced by another device"
	sessionEndedMessage    = "translation session is no longer active"
	quotaExhaustedMessage  = "monthly allowance is used up"
	accountDisabledMessage = "account is disabled"
	authUnavailableMessage = "translation session authorization is unavailable"
)

var DefaultOrigins = map[string]struct{}{
	"http://127.0.0.1:5173": {},
	"http://localhost:5173": {},
}

// Supported start languages come from speechlang (env LIVETRANS_SPEECH_LANGUAGES,
// default zh, en, fr, vi), the same source the Cloud API publishes at
// GET /api/v1/languages.

// CloudAuthorizer is the Cloud-authorization surface the server depends on;
// *cloudauth.Client satisfies it.
type CloudAuthorizer interface {
	Authorize(ctx context.Context, sessionToken string, audio cloudauth.Audio) (cloudauth.Decision, error)
}

// GovernanceTimings bounds periodic Cloud reauthorization. Zero values fall
// back to the documented defaults. The interval must never exceed one second
// and interval+timeout+tolerance must stay inside the five-second governance
// termination deadline including the teardown drain budget; the config loader
// enforces both for deployments.
type GovernanceTimings struct {
	Interval  time.Duration
	Timeout   time.Duration
	Tolerance time.Duration
}

type Options struct {
	ASTClient       ast.Client
	Origins         map[string]struct{}
	Logger          *slog.Logger
	SessionVerifier *sessionauth.Verifier
	CloudAuthorizer CloudAuthorizer
	Governance      GovernanceTimings
	// SupportedLanguages is the start whitelist. The zero value means
	// speechlang.Default() (zh, en, fr, vi).
	SupportedLanguages speechlang.List
	// MaxActive is how many devices may translate at once; 0 means no limit.
	MaxActive int
}

type Server struct {
	astClient       ast.Client
	origins         map[string]struct{}
	logger          *slog.Logger
	sessionVerifier *sessionauth.Verifier
	cloudAuthorizer CloudAuthorizer
	governance      GovernanceTimings
	registry        *connectionRegistry
	languages       speechlang.List
	drain           *drainState
	seats           *seats
	timers          timers
}

func New(opts Options) *Server {
	client := opts.ASTClient
	if client == nil {
		client = ast.UnavailableClient{}
	}
	origins := opts.Origins
	if origins == nil {
		origins = DefaultOrigins
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	languages := opts.SupportedLanguages
	if languages.IsZero() {
		languages = speechlang.Default()
	}
	return &Server{
		astClient: client, origins: origins, logger: logger,
		sessionVerifier: opts.SessionVerifier, cloudAuthorizer: opts.CloudAuthorizer,
		governance: normalizeGovernance(opts.Governance), registry: newConnectionRegistry(),
		languages: languages, drain: newDrainState(), seats: newSeats(opts.MaxActive),
		timers: timers{
			queueWait: queueWait, pingEvery: clientPingEvery, pingWait: clientPingWait,
			writeWait: clientWriteWait, hangUpAfter: hangUpAfter, windUp: connectionWindUp,
		},
	}
}

func normalizeGovernance(timings GovernanceTimings) GovernanceTimings {
	if timings.Interval <= 0 {
		timings.Interval = defaultGovernanceInterval
	}
	if timings.Timeout <= 0 {
		timings.Timeout = defaultGovernanceTimeout
	}
	if timings.Tolerance <= 0 {
		timings.Tolerance = defaultGovernanceTolerance
	}
	return timings
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("/ws/translate", s.translate)
	return mux
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if _, ok := s.origins[origin]; ok {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Vary", "Origin")
	}
	w.Header().Set("Content-Type", "application/json")
	// The Cloud publishes the same version at /api/v1/languages. When the two
	// differ, the app offers languages that cannot be started.
	_, _ = fmt.Fprintf(w, `{"status":"ok","service":"translator-agent","languages_version":%q}`, s.languages.Version())
}

func (s *Server) translate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if _, ok := s.origins[r.Header.Get("Origin")]; !ok {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}

	var sessionToken string
	acceptOptions := &websocket.AcceptOptions{InsecureSkipVerify: true}
	if s.sessionVerifier != nil {
		var ok bool
		sessionToken, ok = sessionTokenFromRequest(r)
		if !ok {
			http.Error(w, "translation session authorization required", http.StatusUnauthorized)
			return
		}
		// Remove the credential-bearing protocol before the handshake so it
		// cannot be selected or retained by downstream request processing.
		r.Header.Set("Sec-WebSocket-Protocol", SessionSubprotocol)
		acceptOptions.Subprotocols = []string{SessionSubprotocol}
	}

	if !s.drain.admit() {
		w.Header().Set("Retry-After", "5")
		http.Error(w, "service is restarting", http.StatusServiceUnavailable)
		return
	}
	defer s.drain.release()

	conn, err := websocket.Accept(w, r, acceptOptions)
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()
	if s.sessionVerifier != nil && conn.Subprotocol() != SessionSubprotocol {
		return
	}

	s.runConnection(context.Background(), conn, sessionToken, r.UserAgent())
}

type startMessage struct {
	Type                   string   `json:"type"`
	SessionID              string   `json:"sessionId"`
	UserID                 string   `json:"userId"`
	InstallID              string   `json:"installId"`
	Mode                   string   `json:"mode"`
	SourceLanguage         string   `json:"sourceLanguage"`
	TargetLanguage         string   `json:"targetLanguage"`
	TargetAudioFormat      string   `json:"targetAudioFormat"`
	TargetAudioRate        int      `json:"targetAudioRate"`
	Provider               string   `json:"provider"`
	CandidateLanguages     []string `json:"candidateLanguages"`
	Voice                  string   `json:"voice"`
	SupportsCompletedTurns bool     `json:"supportsCompletedTurns,omitempty"`
}

type finishMessage struct {
	Type string `json:"type"`
}

type browserEvent struct {
	Type           string `json:"type"`
	Code           string `json:"code,omitempty"`
	Message        string `json:"message,omitempty"`
	LogID          string `json:"logId,omitempty"`
	Language       string `json:"language,omitempty"`
	SegmentID      int64  `json:"segmentId,omitempty"`
	TargetLanguage string `json:"targetLanguage,omitempty"`
	CompletionID   string `json:"completionId,omitempty"`
	SourceText     string `json:"sourceText,omitempty"`
	TranslatedText string `json:"translatedText,omitempty"`
}

type outgoingMessage struct {
	event  *browserEvent
	binary []byte
	// flushed is closed once everything queued before it was written.
	flushed chan struct{}
}

type connectionStart struct {
	ast.StartRequest
	UserID    string
	InstallID string
}

// cloudGovernanceEnabled reports whether this connection carries a verified
// session identity that must also stay authorized by the Cloud lifecycle.
func (s *Server) cloudGovernanceEnabled() bool {
	return s.sessionVerifier != nil && s.cloudAuthorizer != nil
}

// audioMeter counts the speech one connection streamed to the provider. The
// Cloud adds these totals up for the user's monthly allowance.
type audioMeter struct {
	connectionID string
	frames       atomic.Int64
	acknowledged atomic.Int64
}

func newAudioMeter() *audioMeter {
	return &audioMeter{connectionID: newConnectionID()}
}

// newConnectionID returns a random version 4 UUID.
func newConnectionID() string {
	var id [16]byte
	_, _ = rand.Read(id[:])
	id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

// seconds rounds to the nearest second; one frame is 80 ms of 16 kHz PCM.
func (m *audioMeter) seconds() int {
	return int((m.frames.Load()*pcmFrameMilliseconds + 500) / 1000)
}

// audioReportStep is how much new speech a running connection collects before
// it reports again. Every report costs the Cloud a write and a look at the
// allowance, while the authorization itself stays once per interval.
const audioReportStep = 5

// The last report of a connection has no later one to make up for it, and the
// Cloud may be restarting just then.
const finalReportAttempts = 4

// finalReportRetry is a variable for the tests only.
var finalReportRetry = time.Second

// authorizeRunning re-authorizes a running connection and reports its speech
// total once at least audioReportStep seconds are new. The first second is
// reported at once: that is how the Cloud knows the session is in use.
func (s *Server) authorizeRunning(ctx context.Context, sessionToken string, meter *audioMeter) (cloudauth.Decision, error) {
	seconds := meter.seconds()
	if acknowledged := meter.acknowledged.Load(); acknowledged > 0 && int64(seconds)-acknowledged < audioReportStep {
		seconds = 0
	}
	return s.authorizeSession(ctx, sessionToken, meter.connectionID, seconds, meter)
}

// authorizeSession performs one bounded Cloud authorization round trip. An
// empty connectionID marks the first check, before anything was streamed.
func (s *Server) authorizeSession(ctx context.Context, sessionToken, connectionID string, seconds int, meter *audioMeter) (cloudauth.Decision, error) {
	authCtx, cancel := context.WithTimeout(ctx, s.governance.Timeout)
	defer cancel()
	decision, err := s.cloudAuthorizer.Authorize(authCtx, sessionToken, cloudauth.Audio{ConnectionID: connectionID, Seconds: seconds})
	if err == nil && seconds > 0 {
		meter.acknowledged.Store(int64(seconds))
	}
	return decision, err
}

// reportRemainingAudio sends what the last periodic check did not cover, for
// example a face-to-face turn shorter than one interval. The connection is
// already over, so the answer does not matter. The Cloud keeps the highest
// total of a connection, so a repeated report counts once.
func (s *Server) reportRemainingAudio(sessionToken string, meter *audioMeter) {
	seconds := meter.seconds()
	if int64(seconds) <= meter.acknowledged.Load() {
		return
	}
	for attempt := 1; ; attempt++ {
		_, err := s.authorizeSession(context.Background(), sessionToken, meter.connectionID, seconds, meter)
		if err == nil || attempt == finalReportAttempts {
			return
		}
		select {
		case <-time.After(finalReportRetry):
		case <-s.drain.cutOff:
			return
		}
	}
}

// governSession periodically re-authorizes the session token against the
// Cloud lifecycle until the connection ends. A definitive denial terminates
// the connection with the mapped safe code; an unreachable Cloud is
// tolerated for at most the configured window and then fails closed. With
// the configured interval, timeout, and tolerance the connection terminates
// well inside the five-second governance deadline including teardown.
func (s *Server) governSession(ctx context.Context, sessionToken string, meter *audioMeter, terminate func(code, message string)) {
	ticker := time.NewTicker(s.governance.Interval)
	defer ticker.Stop()
	unreachableSince := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			decision, err := s.authorizeRunning(ctx, sessionToken, meter)
			if err != nil {
				if unreachableSince.IsZero() {
					unreachableSince = time.Now()
					continue
				}
				if time.Since(unreachableSince) >= s.governance.Tolerance {
					terminate(AuthUnavailableCode, authUnavailableMessage)
					return
				}
				continue
			}
			if !decision.Active {
				code, message := governanceDenial(nil, decision)
				terminate(code, message)
				return
			}
			unreachableSince = time.Time{}
		}
	}
}

// governanceDenial maps a Cloud authorization failure to the safe client
// vocabulary. Replacement, a used-up allowance and a disabled account are
// distinguishable, because the user acts differently on each; every other
// terminal reason shares the generic ended code so lifecycle detail cannot
// leak, and an unreachable Cloud fails closed with the unavailable code.
func governanceDenial(err error, decision cloudauth.Decision) (code, message string) {
	switch {
	case err != nil:
		return AuthUnavailableCode, authUnavailableMessage
	case decision.Reason == cloudauth.ReasonReplacedByDevice:
		return SessionReplacedCode, sessionReplacedMessage
	case decision.Reason == cloudauth.ReasonQuotaExhausted:
		return QuotaExhaustedCode, quotaExhaustedMessage
	case decision.Reason == cloudauth.ReasonUserDisabled:
		return AccountDisabledCode, accountDisabledMessage
	default:
		return SessionEndedCode, sessionEndedMessage
	}
}

// connectionRegistryKey derives the stable session identity from verified
// claims. Overlapping turns of one session share it.
func connectionRegistryKey(claims sessionauth.Claims) string {
	return claims.UserID + "\x1f" + claims.SessionID + "\x1f" + claims.InstallID
}

// timers is the copy a server took when it was made: a test that changes the
// variables below must not reach the connections of an earlier test.
type timers struct {
	queueWait, pingEvery, pingWait, writeWait, hangUpAfter, windUp time.Duration
}

// These are variables for the tests only. New copies them.
var (
	queueWait = defaultQueueWait
	// A phone that loses its network says nothing, and TCP notices only after
	// minutes. Until then its translation would keep a seat and the provider.
	clientPingEvery = 15 * time.Second
	clientPingWait  = 20 * time.Second
	// After the last event the app hangs up. If it does not, the server does.
	hangUpAfter = 10 * time.Second
	// The provider connection is cut after an hour. Finish the sentence and
	// let the app connect again before that.
	connectionWindUp = 59 * time.Minute
	// A phone in a lift takes nothing for some seconds. What waits for it is
	// not lost: the connection is given up only after this long.
	clientWriteWait = 10 * time.Second
)

func (s *Server) runConnection(parent context.Context, conn *websocket.Conn, sessionToken, userAgent string) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	outgoing := make(chan outgoingMessage, 16)
	writerDone := make(chan struct{})
	// governanceTerminal suppresses every event after a governance terminal
	// event so a cancelled provider or audio worker cannot overwrite the safe
	// termination code the client must act on.
	var governanceTerminal atomic.Bool
	// writing serializes every socket write: the background writer and a
	// synchronous governance terminal write must never overlap. The terminal
	// write waits at most connectionDrainBudget for its turn and as long for
	// the socket, so a wedged or dead one cannot stall teardown past the
	// five-second governance deadline; teardown aborts a write under way.
	writing := make(chan struct{}, 1)
	writeMessage := func(message outgoingMessage, within time.Duration) error {
		turn := time.NewTimer(within)
		defer turn.Stop()
		select {
		case writing <- struct{}{}:
		case <-turn.C:
			return context.DeadlineExceeded
		}
		defer func() { <-writing }()
		writeCtx, writeCancel := context.WithTimeout(context.Background(), within)
		defer writeCancel()
		if message.event != nil {
			return wsjson.Write(writeCtx, conn, *message.event)
		}
		return conn.Write(writeCtx, websocket.MessageBinary, message.binary)
	}
	go func() {
		defer close(writerDone)
		for message := range outgoing {
			// Once the terminal governance event has been written
			// synchronously, queued traffic is stale by definition; dropping
			// it keeps the safe termination code the last word on the socket.
			if governanceTerminal.Load() {
				return
			}
			if message.flushed != nil {
				close(message.flushed)
				continue
			}
			if err := writeMessage(message, s.timers.writeWait); err != nil {
				cancel()
				return
			}
		}
	}()
	// emitMu guards outgoing against close: governance, upstream callbacks,
	// and teardown can race, and sending on a closed channel would panic.
	var emitMu sync.Mutex
	outgoingClosed := false
	defer func() {
		emitMu.Lock()
		outgoingClosed = true
		close(outgoing)
		emitMu.Unlock()
		select {
		case <-writerDone:
		case <-time.After(connectionDrainBudget):
			// Unstick a wedged writer; the handler's deferred CloseNow then
			// aborts its in-flight write regardless.
		}
	}()
	sendMessage := func(message outgoingMessage) bool {
		emitMu.Lock()
		defer emitMu.Unlock()
		if outgoingClosed {
			return false
		}
		select {
		case outgoing <- message:
			return true
		case <-ctx.Done():
			return false
		}
	}
	emitMessage := func(message outgoingMessage) bool {
		if governanceTerminal.Load() {
			return false
		}
		return sendMessage(message)
	}
	emit := func(event browserEvent) bool {
		return emitMessage(outgoingMessage{event: &event})
	}

	// terminate writes the last event synchronously before cancelling:
	// cancelling unblocks the blocked reader and coder/websocket then closes
	// the socket immediately, which would race the background writer flush
	// and drop the code the client must act on.
	terminate := func(sessionID, direction, event, code, message string) {
		if governanceTerminal.CompareAndSwap(false, true) {
			s.logError(sessionID, direction, event, code, "")
			_ = writeMessage(outgoingMessage{event: &browserEvent{Type: "error", Code: code, Message: message}}, connectionDrainBudget)
			cancel()
		}
	}

	start, err := readStart(ctx, conn, s.sessionVerifier != nil, s.languages)
	if err != nil {
		s.logError("", "", "start_rejected", errorCode(err), "")
		emit(browserEvent{Type: "error", Code: errorCode(err), Message: "invalid start request"})
		return
	}
	direction := start.SourceLanguage + "→" + start.TargetLanguage
	var claims sessionauth.Claims
	if s.sessionVerifier != nil {
		var err error
		claims, err = s.sessionVerifier.Verify(sessionToken, sessionauth.Expected{
			Subject: start.UserID, UserID: start.UserID, SessionID: start.SessionID, InstallID: start.InstallID,
		})
		if err != nil {
			s.logError(start.SessionID, direction, "session_auth_rejected", "TRANSLATION_AUTH_INVALID", "")
			emit(browserEvent{Type: "error", Code: "TRANSLATION_AUTH_INVALID", Message: "translation session authorization failed"})
			return
		}
	}
	translated := false
	// Without authorization there is no user, only the session.
	device := start.UserID + "\x1f" + start.InstallID + "\x1f"
	if s.sessionVerifier == nil {
		device += start.SessionID
	}
	count, ok := s.seats.take(device, time.Now())
	if !ok {
		s.logError(start.SessionID, direction, "server_full", serverBusyCode, "")
		emit(browserEvent{Type: "error", Code: serverBusyCode, Message: serverBusyMessage})
		return
	}
	defer func() { s.seats.leave(device, time.Now(), translated) }()
	client, version, system := clientInfo(userAgent)
	s.logger.Info("agent event", "session", start.SessionID, "event", "seat_taken", "active", count, "limit", s.seats.limit,
		"client", client, "app_version", version, "os", system)
	// Cloud governance: consult the persisted session lifecycle before the
	// provider starts, so an already ended, replaced, revoked, or otherwise
	// terminated session never reaches the provider. An unreachable Cloud is
	// an immediate fail-closed denial: the session has not been proven active.
	meter := newAudioMeter()
	if s.cloudGovernanceEnabled() {
		decision, err := s.authorizeSession(ctx, sessionToken, "", 0, meter)
		if err != nil || !decision.Active {
			code, message := governanceDenial(err, decision)
			s.logError(claims.SessionID, direction, "session_governance_denied", code, "")
			emit(browserEvent{Type: "error", Code: code, Message: message})
			return
		}
		var handle *registeredConnection
		handle = s.registry.register(connectionRegistryKey(claims), cancel)
		defer s.registry.unregister(handle)
		go s.governSession(ctx, sessionToken, meter, func(code, message string) {
			terminate(claims.SessionID, direction, "session_governance_terminated", code, message)
		})
		// Runs after the audio worker stopped, and in the background so the
		// socket closes without waiting for the Cloud.
		defer func() {
			s.drain.hold()
			go func() {
				defer s.drain.release()
				s.reportRemainingAudio(sessionToken, meter)
			}()
		}()
	}
	s.logError(start.SessionID, direction, "start_received", "", "")
	startedAt := time.Now()
	if closed(s.drain.windUp) {
		emit(browserEvent{Type: "error", Code: restartingCode, Message: restartingMessage})
		return
	}
	go func() {
		select {
		case <-s.drain.cutOff:
			terminate(start.SessionID, direction, "restart_cut_off", restartingCode, restartingMessage)
		case <-ctx.Done():
		}
	}()
	logTiming := func(attrs ...any) {
		s.logger.Info("agent event", append([]any{"session", start.SessionID, "direction", direction, "event", "translation_timing"}, attrs...)...)
	}
	timing := newTurnTiming(logTiming)
	defer timing.end()

	// serverFinished means that a restart ended the audio, not the client.
	// Then the provider's "finished" is only true for the client when it had
	// said everything anyway.
	var serverFinished, clientFinished, audioDropped atomic.Bool
	upstreamDone := make(chan struct{})
	var upstreamMu sync.Mutex
	upstreamTerminal := false
	// Hanging up starts at upstreamDone, so the last event has to be queued
	// first: a restart hangs up at once and would overtake it.
	endUpstream := func(last browserEvent) {
		upstreamTerminal = true
		emit(last)
		close(upstreamDone)
	}
	sink := &eventSink{emit: func(event ast.Event) {
		s.logASTEvent(start.SessionID, direction, event)
		timing.observe(event, time.Now())
		upstreamMu.Lock()
		defer upstreamMu.Unlock()
		if upstreamTerminal {
			return
		}
		switch event.Type {
		case "tts_start", "tts_end":
			// Volcengine sentence boundaries have no client-visible semantics.
			return
		case "provider_renewed":
			// Qwen heard only noise for a minute and got a new connection.
			// It is in the log; the client has nothing to do.
			return
		case "tts_audio":
			if start.Mode == ast.ModeSubtitles {
				return
			}
			if len(event.Binary) == 0 || len(event.Binary)%2 != 0 {
				endUpstream(browserEvent{Type: "error", Code: "TRANSLATION_PROTOCOL_ERROR", Message: "translation service returned invalid PCM"})
				return
			}
			// The released Android client expects a tts event before every PCM frame.
			// Volcengine emits a continuous stream without segment metadata, so bind it
			// to one stable session segment using the negotiated target language.
			if event.SegmentID == 0 {
				emit(browserEvent{Type: "tts", SegmentID: 1, TargetLanguage: start.TargetLanguage})
			} else {
				emit(browserEvent{Type: "tts", SegmentID: event.SegmentID, TargetLanguage: event.TargetLanguage})
			}
			emitMessage(outgoingMessage{binary: append([]byte(nil), event.Binary...)})
		case "detected_language":
			endUpstream(browserEvent{Type: "error", Code: "TRANSLATION_PROTOCOL_ERROR", Message: "translation service returned an unsupported event"})
			return
		case "source_partial", "source_final", "translation_partial", "translation_final":
			if strings.TrimSpace(event.Message) == "" {
				return
			}
			emit(browserEvent{Type: event.Type, Message: event.Message, LogID: event.LogID, SegmentID: event.SegmentID, TargetLanguage: event.TargetLanguage})
		case "turn_completed":
			if start.SupportsCompletedTurns {
				emit(browserEvent{Type: event.Type, CompletionID: event.CompletionID, SourceText: event.SourceText, TranslatedText: event.TranslatedText})
			}
		case "finished":
			if serverFinished.Load() && (audioDropped.Load() || !clientFinished.Load()) {
				endUpstream(browserEvent{Type: "error", Code: restartingCode, Message: restartingMessage})
				return
			}
			endUpstream(browserEvent{Type: "finished"})
		case "error":
			endUpstream(browserEvent{Type: "error", Code: event.Code, Message: event.Message, LogID: event.LogID})
		default:
			endUpstream(browserEvent{Type: "error", Code: "TRANSLATION_PROTOCOL_ERROR", Message: "translation service returned an unsupported event"})
		}
	}}
	astSession, err := s.astClient.Start(ctx, start.StartRequest, sink)
	if err != nil {
		code := "VOLCENGINE_CONNECT_FAILED"
		var qwenError ast.QwenError
		if errors.As(err, &qwenError) {
			code = qwenError.Code
			if qwenError.Upstream != "" {
				s.logger.Info("agent event", "session", start.SessionID, "direction", direction, "event", "provider_refused", "upstream_code", qwenError.Upstream)
			}
		} else if errors.Is(err, ast.ErrCodecUnavailable) {
			code = "AST_CODEC_UNAVAILABLE"
		} else if errors.Is(err, ast.ErrProviderUnavailable) {
			code = "TRANSLATION_PROVIDER_UNAVAILABLE"
		}
		message := "translation service is unavailable"
		if code == ast.QwenRateLimited {
			message = serverBusyMessage
		}
		logID := ast.ErrorLogID(err)
		s.logError(start.SessionID, direction, "ast_start_failed", code, logID)
		emit(browserEvent{Type: "error", Code: code, Message: message, LogID: logID})
		return
	}
	defer func() {
		_ = astSession.Close()
		if reporter, ok := astSession.(ast.UsageReporter); ok {
			used := reporter.Usage()
			s.logger.Info("agent event", "session", start.SessionID, "direction", direction, "event", "provider_usage",
				"audio_seconds", meter.seconds(), "connections", used.Connections, "audio_in_tokens", used.AudioInTokens,
				"audio_out_tokens", used.AudioOutTokens, "text_out_tokens", used.TextOutTokens)
		}
	}()
	translated = true
	logTiming("start_to_ready_ms", time.Since(startedAt).Milliseconds())

	if !emit(browserEvent{Type: "ready"}) {
		return
	}
	// Usually the app hangs up. A restart cannot wait for that.
	go func() {
		select {
		case <-upstreamDone:
		case <-ctx.Done():
			return
		}
		status := websocket.StatusNormalClosure
		late := time.NewTimer(s.timers.hangUpAfter)
		defer late.Stop()
		select {
		case <-late.C:
		case <-s.drain.draining:
			status = websocket.StatusServiceRestart
		case <-ctx.Done():
			return
		}
		flushed := make(chan struct{})
		if !sendMessage(outgoingMessage{flushed: flushed}) {
			return
		}
		select {
		case <-flushed:
			_ = conn.Close(status, "")
		case <-ctx.Done():
		}
	}()
	sink.activate()
	// The provider may have reported by itself why it cannot go on.
	upstreamReported := func() bool {
		upstreamMu.Lock()
		defer upstreamMu.Unlock()
		return upstreamTerminal
	}
	queue := make(chan []byte, QueueCapacity)
	workerDone := make(chan struct{})
	var windingUp atomic.Bool
	sendAudio := func(pcm []byte) bool {
		if err := astSession.SendAudio(ctx, pcm); err != nil {
			// A governance cancellation is not an upstream failure; stay
			// silent so the safe termination code survives.
			if ctx.Err() == nil {
				s.logError(start.SessionID, direction, "audio_send_failed", "VOLCENGINE_SESSION_FAILED", "")
				_ = astSession.Close()
				// The provider may report the same failure. The client gets
				// one error and hangs up; cancelling here would drop it.
				upstreamMu.Lock()
				if !upstreamTerminal {
					endUpstream(browserEvent{Type: "error", Code: "VOLCENGINE_SESSION_FAILED", Message: "translation session failed"})
				}
				upstreamMu.Unlock()
			}
			return false
		}
		meter.frames.Add(1)
		return true
	}
	go func() {
		defer close(workerDone)
		tooLong := time.NewTimer(s.timers.windUp)
		defer tooLong.Stop()
		for {
			select {
			case pcm, open := <-queue:
				if !open || !sendAudio(pcm) {
					return
				}
				continue
			case <-s.drain.windUp:
			case <-tooLong.C:
			}
			// Translate what was already said, then end the sentence. The
			// client keeps the audio that arrives from here on.
			windingUp.Store(true)
			for waiting := true; waiting; {
				select {
				case pcm, open := <-queue:
					if !open || !sendAudio(pcm) {
						return
					}
				default:
					waiting = false
				}
			}
			serverFinished.Store(true)
			s.logError(start.SessionID, direction, "wind_up", "", "")
			if err := astSession.Finish(ctx); err != nil && ctx.Err() == nil && !upstreamReported() {
				terminate(start.SessionID, direction, "finish_failed", restartingCode, restartingMessage)
			}
			return
		}
	}()
	queueClosed := false
	defer func() {
		if !queueClosed {
			close(queue)
			<-workerDone
		}
	}()

	// Pings are answered inside conn.Read, so they start with the read loop.
	// Anything the client sends shows that it is there: on a slow network the
	// answer waits behind the audio.
	var lastHeard atomic.Int64
	go func() {
		every := time.NewTicker(s.timers.pingEvery)
		defer every.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-every.C:
			}
			asked := time.Now()
			pingCtx, pingCancel := context.WithTimeout(ctx, s.timers.pingWait)
			err := conn.Ping(pingCtx)
			pingCancel()
			if err != nil && ctx.Err() == nil && lastHeard.Load() > asked.UnixNano() {
				continue
			}
			// The ping could not even be sent behind a message that the phone
			// does not take yet. That message has its own limit.
			if err != nil && ctx.Err() == nil && len(writing) > 0 && time.Since(asked) < s.timers.pingWait {
				continue
			}
			if err != nil {
				if ctx.Err() == nil {
					s.logError(start.SessionID, direction, "client_gone", "", "")
					cancel()
				}
				return
			}
		}
	}()

	finished := false
	for ctx.Err() == nil {
		messageType, payload, err := conn.Read(ctx)
		if err != nil {
			// Nobody is left to hear it: stop sending what still waits, and
			// give up a provider connection that is just being opened.
			cancel()
			return
		}
		lastHeard.Store(time.Now().UnixNano())
		switch messageType {
		case websocket.MessageBinary:
			if finished || len(payload) != PCMFrameBytes {
				s.logError(start.SessionID, direction, "audio_rejected", "INVALID_PCM_FRAME", "")
				emit(browserEvent{Type: "error", Code: "INVALID_PCM_FRAME", Message: "audio frame must be exactly 2560 bytes"})
				return
			}
			if windingUp.Load() {
				audioDropped.Store(true)
				continue
			}
			select {
			case queue <- payload:
				continue
			default:
			}
			// After a network stall the client's audio arrives all at once.
			// Stop reading for a moment instead of dropping the sentence.
			full := time.NewTimer(s.timers.queueWait)
			select {
			case queue <- payload:
				full.Stop()
			case <-workerDone:
				full.Stop()
				audioDropped.Store(true)
			case <-ctx.Done():
				full.Stop()
				return
			case <-full.C:
				s.logError(start.SessionID, direction, "queue_overflow", "AUDIO_QUEUE_OVERFLOW", "")
				// It is the provider that is not taking the audio, so for the client
				// this is a provider that broke off: reconnect and carry on.
				emit(browserEvent{Type: "error", Code: "AUDIO_QUEUE_OVERFLOW", Message: "translation session failed"})
				return
			}
		case websocket.MessageText:
			if err := validateFinish(payload); err != nil {
				s.logError(start.SessionID, direction, "message_rejected", "INVALID_MESSAGE", "")
				emit(browserEvent{Type: "error", Code: "INVALID_MESSAGE", Message: "invalid session message"})
				return
			}
			if finished {
				continue
			}
			finished = true
			timing.finished(time.Now())
			close(queue)
			<-workerDone
			queueClosed = true
			if serverFinished.Load() {
				if len(queue) > 0 {
					audioDropped.Store(true)
				}
				clientFinished.Store(true)
				continue
			}
			if err := astSession.Finish(ctx); err != nil {
				s.logError(start.SessionID, direction, "finish_failed", "VOLCENGINE_SESSION_FAILED", "")
				if !upstreamReported() {
					emit(browserEvent{Type: "error", Code: "VOLCENGINE_SESSION_FAILED", Message: "translation session failed"})
				}
				return
			}
			s.logError(start.SessionID, direction, "finish_sent", "", "")
		default:
			emit(browserEvent{Type: "error", Code: "INVALID_MESSAGE", Message: "unsupported WebSocket message"})
			return
		}
	}
}

type eventSink struct {
	mu      sync.Mutex
	active  bool
	pending []ast.Event
	emit    func(ast.Event)
}

func (s *eventSink) Emit(event ast.Event) {
	event.Binary = append([]byte(nil), event.Binary...)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.active {
		s.pending = append(s.pending, event)
		return
	}
	s.emit(event)
}

func (s *eventSink) activate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active = true
	for _, event := range s.pending {
		s.emit(event)
	}
	s.pending = nil
}

func readStart(ctx context.Context, conn *websocket.Conn, authRequired bool, languages speechlang.List) (connectionStart, error) {
	readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	messageType, payload, err := conn.Read(readCtx)
	if err != nil {
		return connectionStart{}, fmt.Errorf("invalid start: %w", err)
	}
	if messageType != websocket.MessageText {
		return connectionStart{}, errors.New("INVALID_START")
	}
	return parseStart(payload, authRequired, languages)
}

func parseStart(payload []byte, authRequired bool, languages speechlang.List) (connectionStart, error) {
	var message startMessage
	decoder := json.NewDecoder(strings.NewReader(string(payload)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&message); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return connectionStart{}, errors.New("INVALID_START")
	}
	if message.Provider != "" && message.Provider != "volcengine" {
		return connectionStart{}, errors.New("INVALID_START")
	}
	if message.Type != "start" || !validUUID(message.SessionID) || (message.Mode != ast.ModeSpeech && message.Mode != ast.ModeSubtitles) ||
		!languages.Contains(message.SourceLanguage) || !languages.Contains(message.TargetLanguage) ||
		message.SourceLanguage == message.TargetLanguage || message.TargetAudioFormat != "pcm" || message.TargetAudioRate != 16000 ||
		len(message.CandidateLanguages) != 0 || message.Voice != "" ||
		(authRequired && (strings.TrimSpace(message.UserID) == "" || strings.TrimSpace(message.InstallID) == "")) ||
		(!authRequired && (message.UserID != "" || message.InstallID != "")) {
		return connectionStart{}, errors.New("INVALID_START")
	}
	return connectionStart{
		StartRequest: ast.StartRequest{SessionID: message.SessionID, Mode: message.Mode, SourceLanguage: message.SourceLanguage, TargetLanguage: message.TargetLanguage, TargetAudioFormat: message.TargetAudioFormat, TargetAudioRate: message.TargetAudioRate, Provider: "volcengine", SupportsCompletedTurns: message.SupportsCompletedTurns},
		UserID:       message.UserID, InstallID: message.InstallID,
	}, nil
}

func sessionTokenFromRequest(r *http.Request) (string, bool) {
	var token string
	hasApplicationProtocol := false
	for _, header := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, raw := range strings.Split(header, ",") {
			protocol := strings.TrimSpace(raw)
			switch {
			case protocol == SessionSubprotocol:
				if hasApplicationProtocol {
					return "", false
				}
				hasApplicationProtocol = true
			case strings.HasPrefix(protocol, SessionTokenProtocolPrefix):
				if token != "" {
					return "", false
				}
				token = strings.TrimPrefix(protocol, SessionTokenProtocolPrefix)
				if token == "" || len(token) > maxSessionTokenBytes || strings.Count(token, ".") != 2 {
					return "", false
				}
			default:
				return "", false
			}
		}
	}
	return token, hasApplicationProtocol && token != ""
}

func validateFinish(payload []byte) error {
	var message finishMessage
	decoder := json.NewDecoder(strings.NewReader(string(payload)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&message); err != nil || decoder.Decode(&struct{}{}) != io.EOF || message.Type != "finish" {
		return errors.New("INVALID_MESSAGE")
	}
	return nil
}

func validUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, char := range value {
		switch i {
		case 8, 13, 18, 23:
			if char != '-' {
				return false
			}
		default:
			if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') || (char >= 'A' && char <= 'F')) {
				return false
			}
		}
	}
	return true
}

func errorCode(err error) string {
	if err == nil {
		return ""
	}
	return "INVALID_START"
}

func (s *Server) logError(session, direction, event, code, logID string) {
	attrs := []any{"session", session, "direction", direction, "event", event, "error_code", code, "logId", logID}
	s.logger.Info("agent event", attrs...)
}

func (s *Server) logASTEvent(session, direction string, event ast.Event) {
	attrs := []any{
		"session", session,
		"direction", direction,
		"event", "ast_" + event.Type,
		"error_code", event.Code,
		"logId", event.LogID,
	}
	if event.Type == "error" && event.UpstreamStatus != 0 {
		attrs = append(attrs, "upstream_status", event.UpstreamStatus)
	}
	if event.UpstreamCode != "" {
		attrs = append(attrs, "upstream_code", event.UpstreamCode)
	}
	// Audio chunks and partial transcripts arrive many times a second per
	// session; logging them at Info dominated log volume and cost. Errors and
	// sentence-level events stay at Info.
	switch event.Type {
	case "tts_audio", "source_partial", "translation_partial":
		s.logger.Debug("agent event", attrs...)
	default:
		s.logger.Info("agent event", attrs...)
	}
}
