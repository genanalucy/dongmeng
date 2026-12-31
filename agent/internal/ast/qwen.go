package ast

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"translator-agent/internal/config"
)

const qwenModel = "qwen3.8-livetranslate-flash-realtime"

// Only fixed error codes cross this boundary, never provider messages/credentials.
// QwenRateLimited means that the whole Qwen account opened too many
// connections in the last minute. It passes by itself.
const QwenRateLimited = "QWEN_RATE_LIMITED"

func qwenThrottled(code string) bool {
	code = strings.ToLower(code)
	return strings.Contains(code, "throttling") || strings.Contains(code, "limit_requests") || strings.Contains(code, "rate_limit")
}

// qwenSetupError names why a new connection ended before it was ready. Qwen may
// also refuse a connection over the limit by accepting it and closing it with
// "Requests rate limit exceeded, please try again later." as the reason.
func qwenSetupError(err error) QwenError {
	var closed websocket.CloseError
	if errors.As(err, &closed) && strings.Contains(strings.ToLower(closed.Reason), "rate limit") {
		return QwenError{Code: QwenRateLimited}
	}
	return QwenError{Code: "QWEN_SESSION_UPDATE_FAILED"}
}

// qwenRefusal names why Qwen did not open a connection at all, as it does
// for an unpaid account or a wrong key: its own code, or else the HTTP status.
func qwenRefusal(response *http.Response) string {
	if response == nil {
		return ""
	}
	var event qwenEvent
	if response.Body != nil {
		_ = json.NewDecoder(response.Body).Decode(&event)
	}
	if code := upstreamCode(event.failure().Code); code != "" {
		return code
	}
	return "HTTP_" + strconv.Itoa(response.StatusCode)
}

type QwenError struct {
	Code string
	// Upstream is Qwen's own code, for the log only. It may be empty.
	Upstream string
}

func (e QwenError) Error() string { return e.Code }

// Provider selection is explicit. Neither provider silently falls back to the other.
func NewRoutingClient(volc Client, cfg config.Config) Client {
	if cfg.TranslationProvider == "qwen" {
		return NewQwenClient(cfg)
	}
	return volc
}

type qwenClient struct {
	apiKey, host string
	httpClient   *http.Client
	keeper       *qwenKeeper // nil: every session has a connection of its own
}

const qwenConnectionLimit = time.Hour

// These are variables for the tests only.
var (
	qwenPingEvery = 15 * time.Second
	qwenPingWait  = 20 * time.Second
	// A dial that fails sooner than this is made once more.
	qwenRedialWithin = 3 * time.Second
	// After the last audio Qwen may be silent this long. While it still
	// translates it gets more: after a network break the app sends up to 90
	// seconds of speech at once.
	qwenFinishQuiet = 20 * time.Second
	qwenFinishLimit = time.Minute
)

const qwenRedialPause = 200 * time.Millisecond

func NewQwenClient(cfg config.Config) Client {
	client := qwenClient{apiKey: cfg.DashScopeAPIKey, host: cfg.QwenAPIHost}
	if cfg.QwenKeepConnections {
		client.keeper = newQwenKeeper()
	}
	return client
}
func (c qwenClient) Start(ctx context.Context, request StartRequest, sink EventSink) (Session, error) {
	if c.apiKey == "" || c.host == "" {
		return nil, QwenError{Code: "QWEN_CONFIGURATION_MISSING"}
	}
	steadyCtx, stop := context.WithCancel(ctx)
	steady := &qwenSteadySession{client: c, request: request, sink: sink, ctx: steadyCtx, cancel: stop, until: time.Now().Add(qwenConnectionLimit)}
	session, turn, err := c.connect(steadyCtx, request, sink, 25*time.Second, qwenConnectionLimit)
	if err != nil {
		stop()
		return nil, err
	}
	steady.current, steady.turnNow = session, turn
	return steady, nil
}

// open makes one connection, ready for audio, that lives for limit at most.
func (c qwenClient) open(ctx context.Context, request StartRequest, sink EventSink, within, limit time.Duration) (*qwenSession, error) {
	return c.openKept(ctx, request, sink, within, limit, "")
}

// openKept is open for a connection that is kept under key, unless that is empty.
func (c qwenClient) openKept(ctx context.Context, request StartRequest, sink EventSink, within, limit time.Duration, key string) (*qwenSession, error) {
	opening, opened := context.WithTimeout(ctx, within)
	defer opened()
	endpoint := url.URL{Scheme: "wss", Host: c.host, Path: "/api-ws/v1/realtime"}
	query := endpoint.Query()
	query.Set("model", qwenModel)
	endpoint.RawQuery = query.Encode()
	dialCtx, cancel := context.WithTimeout(opening, 10*time.Second)
	dial := func() (*websocket.Conn, *http.Response, error) {
		if c.keeper != nil {
			c.keeper.dials()
		}
		return websocket.Dial(dialCtx, endpoint.String(), &websocket.DialOptions{HTTPClient: c.httpClient, HTTPHeader: http.Header{"Authorization": {"Bearer " + c.apiKey}}})
	}
	dialedAt := time.Now()
	conn, response, err := dial()
	if err != nil && response == nil && time.Since(dialedAt) < qwenRedialWithin {
		// The network lost it before the provider answered. No audio was sent,
		// and face to face every sentence opens a connection of its own.
		select {
		case <-time.After(qwenRedialPause):
			conn, response, err = dial()
		case <-dialCtx.Done():
		}
	}
	cancel()
	if err != nil {
		if response != nil && response.StatusCode == http.StatusTooManyRequests {
			return nil, QwenError{Code: QwenRateLimited, Upstream: qwenRefusal(response)}
		}
		return nil, QwenError{Code: "QWEN_CONNECT_FAILED", Upstream: qwenRefusal(response)}
	}
	conn.SetReadLimit(2 << 20)
	sessionCtx, stop := context.WithCancel(ctx)
	s := &qwenSession{conn: conn, sink: sink, ctx: sessionCtx, cancel: stop, done: make(chan struct{}), renewable: true, source: make(map[string]string), translation: make(map[string]string)}
	readyCtx, readyCancel := context.WithTimeout(opening, 15*time.Second)
	defer readyCancel()
	// Speech is most of what the phone downloads. Do not ask for it when the
	// user turned it off.
	silent := request.Mode == ModeSubtitles
	modalities := []string{"text", "audio"}
	if silent {
		modalities = modalities[:1]
	}
	update := map[string]any{"type": "session.update", "session": map[string]any{
		"output_modalities":  modalities,
		"audio":              map[string]any{"input": map[string]any{"format": map[string]any{"type": "pcm", "sample_rate": 16000}, "turn_detection": map[string]any{"type": "server_vad"}}},
		"enable_voice_clone": false,
		"translation":        map[string]string{"language": request.TargetLanguage},
	}}
	if err = s.write(readyCtx, update); err != nil {
		s.Close()
		return nil, qwenSetupError(err)
	}
	for {
		var event qwenEvent
		if err = wsjson.Read(readyCtx, conn, &event); err != nil {
			s.Close()
			return nil, qwenSetupError(err)
		}
		if event.Code != "" || event.Type == "error" {
			s.Close()
			failure := event.failure()
			if qwenThrottled(failure.Code) {
				return nil, QwenError{Code: QwenRateLimited, Upstream: upstreamCode(failure.Code)}
			}
			return nil, QwenError{Code: "QWEN_SESSION_REJECTED", Upstream: upstreamCode(failure.Code)}
		}
		if event.Type == "session.updated" {
			if !validQwenSession(event.Session, silent) {
				s.Close()
				return nil, QwenError{Code: "QWEN_SESSION_FORMAT_MISMATCH"}
			}
			break
		}
	}
	s.readyAt = time.Now()
	if key != "" {
		s.keeper, s.keepKey, s.past = c.keeper, key, make(map[string]bool)
		s.begin(sink, 1)
	}
	go s.readLoop()
	go s.watch()
	go func() {
		select {
		case <-sessionCtx.Done():
			s.Close()
		case <-s.done:
		}
	}()
	// Bound even a continuously-fed forgotten session; no automatic paid reconnect.
	// Cloud now keeps a session authorized while it is connected, so this is the
	// longest one translation runs without the client connecting again.
	s.timerMu.Lock()
	select {
	case <-s.done:
	default:
		s.lifetimeTimer = time.AfterFunc(limit, func() {
			s.terminal(Event{Type: "error", Code: "QWEN_SESSION_LIMIT", Message: "translation session reached its time limit"})
		})
	}
	s.timerMu.Unlock()
	return s, nil
}

type qwenAudioFormat struct {
	Type       string `json:"type"`
	SampleRate int    `json:"sample_rate"`
}
type qwenSessionConfig struct {
	Model string `json:"model"`
	Audio struct {
		Input struct {
			Format qwenAudioFormat `json:"format"`
		} `json:"input"`
		Output struct {
			Format qwenAudioFormat `json:"format"`
		} `json:"output"`
	} `json:"audio"`
}

func validQwenSession(s qwenSessionConfig, silent bool) bool {
	return s.Model == qwenModel && s.Audio.Input.Format.Type == "pcm" && s.Audio.Input.Format.SampleRate == 16000 &&
		(silent || s.Audio.Output.Format.Type == "pcm" && s.Audio.Output.Format.SampleRate == 24000)
}

type qwenSession struct {
	conn            *websocket.Conn
	sink            EventSink
	ctx             context.Context
	cancel          context.CancelFunc
	done            chan struct{}
	closeOnce       sync.Once
	terminalOnce    sync.Once
	finishOnce      sync.Once
	finishErr       error
	writeMu         sync.Mutex
	timerMu         sync.Mutex
	finishTimer     *time.Timer
	finishBy        time.Time    // guarded by timerMu, like the timers
	lastHeard       atomic.Int64 // when Qwen last sent something, or it was passed on
	lifetimeTimer   *time.Timer
	source          map[string]string
	translation     map[string]string
	resampler       pcm24To16
	audioInProgress bool
	readyAt         time.Time

	endMu     sync.Mutex
	renewable bool // somebody opens a new connection when this one heard no speech
	noSpeech  bool
	finishing bool
	usage     qwenUsage // guarded by endMu

	// Only for a kept connection, see qwen_keep.go. turnMu is taken before endMu.
	keeper      *qwenKeeper
	keepKey     string
	idleSince   time.Time
	idleTimer   *time.Timer
	turnMu      sync.Mutex
	turn        *qwenTurn // nil while nobody uses it
	audioSent   time.Duration
	tellsSpeech bool
	past        map[string]bool // items of turns that are over
	handling    bool            // readLoop still delivers what an event brought
}

// qwenUsage adds up over a connection: the latest report is the total. The
// input's text tokens are Qwen's own prompt and are not charged.
type qwenUsage struct {
	Input struct {
		Audio int64 `json:"audio_tokens"`
	} `json:"input_tokens_details"`
	Output struct {
		Audio int64 `json:"audio_tokens"`
		Text  int64 `json:"text_tokens"`
	} `json:"output_tokens_details"`
}

func (s *qwenSession) write(ctx context.Context, m any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	writeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return wsjson.Write(writeCtx, s.conn, m)
}
func (s *qwenSession) SendAudio(ctx context.Context, pcm []byte) error {
	if len(pcm)%2 != 0 {
		return QwenError{Code: "QWEN_INVALID_PCM"}
	}
	s.turnMu.Lock()
	if s.turn != nil {
		s.turn.frames++
	}
	s.turnMu.Unlock()
	return s.append(ctx, pcm)
}

func (s *qwenSession) append(ctx context.Context, pcm []byte) error {
	s.turnMu.Lock()
	s.audioSent += time.Duration(len(pcm)) * time.Second / 32000
	s.turnMu.Unlock()
	err := s.write(ctx, map[string]any{"type": "input_audio_buffer.append", "audio": base64.StdEncoding.EncodeToString(pcm)})
	if err != nil && s.keeper != nil {
		s.keeper.drop(s.keepKey)
	}
	return err
}
func (s *qwenSession) Finish(ctx context.Context) error {
	s.endMu.Lock()
	gone := s.noSpeech
	s.finishing = !gone
	s.endMu.Unlock()
	if gone {
		return errQwenNoSpeech
	}
	s.finishOnce.Do(func() {
		s.finishErr = s.write(ctx, map[string]string{"type": "session.finish"})
		if s.finishErr != nil {
			s.Close()
			return
		}
		s.timerMu.Lock()
		select {
		case <-s.done:
		default:
			s.finishBy = time.Now().Add(qwenFinishLimit)
			s.finishTimer = time.AfterFunc(qwenFinishQuiet, func() {
				s.terminal(Event{Type: "error", Code: "QWEN_FINISH_TIMEOUT", Message: "translation session did not finish in time"})
			})
		}
		s.timerMu.Unlock()
	})
	return s.finishErr
}

// heard notes a sign of life, and gives a connection that is finishing more time.
func (s *qwenSession) heard() {
	s.lastHeard.Store(time.Now().UnixNano())
	s.timerMu.Lock()
	defer s.timerMu.Unlock()
	if s.finishTimer != nil && !s.closed() {
		s.finishTimer.Reset(max(0, min(qwenFinishQuiet, time.Until(s.finishBy))))
	}
}

func (s *qwenSession) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		close(s.done)
		_ = s.conn.CloseNow()
		s.timerMu.Lock()
		if s.finishTimer != nil {
			s.finishTimer.Stop()
		}
		if s.lifetimeTimer != nil {
			s.lifetimeTimer.Stop()
		}
		s.timerMu.Unlock()
	})
	return nil
}
func (s *qwenSession) terminal(e Event) {
	s.Close() // Never retain a billable connection while downstream delivery blocks.
	if e.Type == "error" && s.keeper != nil {
		s.keeper.drop(s.keepKey)
	}
	s.terminalOnce.Do(func() { s.deliver(e) })
}

type qwenEvent struct {
	Code           string                 `json:"code"`
	Message        json.RawMessage        `json:"message"`
	Error          json.RawMessage        `json:"error"`
	Type           string                 `json:"type"`
	ItemID         string                 `json:"item_id"`
	ResponseID     string                 `json:"response_id"`
	Delta          string                 `json:"delta"`
	Text           string                 `json:"text"`
	Transcript     string                 `json:"transcript"`
	Session        qwenSessionConfig      `json:"session"`
	PreviousItemID string                 `json:"previous_item_id"`
	AudioStart     *int64                 `json:"audio_start_ms"`
	Item           qwenCompletionWireItem `json:"item"`
	Response       struct {
		ID     string                   `json:"id"`
		Output []qwenCompletionWireItem `json:"output"`
		Status string                   `json:"status"`
		Usage  json.RawMessage          `json:"usage"`
	} `json:"response"`
}

// replyID names the sentence a text or audio piece belongs to.
func (e qwenEvent) replyID() string {
	if e.ItemID != "" {
		return e.ItemID
	}
	return e.ResponseID
}

// watch notices a connection that died without a word: the audio would go
// nowhere for minutes. It only relies on pings once one was answered.
func (s *qwenSession) watch() {
	every := time.NewTicker(qwenPingEvery)
	defer every.Stop()
	for answered := false; ; {
		select {
		case <-s.done:
			return
		case <-every.C:
		}
		asked := time.Now()
		ctx, cancel := context.WithTimeout(s.ctx, qwenPingWait)
		err := s.conn.Ping(ctx)
		cancel()
		if err == nil {
			answered = true
			continue
		}
		// The answer waits behind the speech that Qwen sent before it.
		if s.ctx.Err() == nil && s.lastHeard.Load() > asked.UnixNano() {
			continue
		}
		// A hang-up fails the ping too, and readLoop knows the reason for it.
		select {
		case <-s.done:
		case <-time.After(qwenEndWait):
		}
		if answered && s.ctx.Err() == nil {
			s.terminal(Event{Type: "error", Code: "QWEN_CONNECTION_CLOSED", Message: "translation connection closed before completion"})
		}
		return
	}
}

func (s *qwenSession) readLoop() {
	defer s.Close()
	var completions qwenCompletionCollector
	for {
		var e qwenEvent
		if err := wsjson.Read(s.ctx, s.conn, &e); err != nil {
			if qwenClosedForNoSpeech(err) && s.quitWithoutSpeech() {
				return
			}
			if s.ctx.Err() == nil {
				s.terminal(Event{Type: "error", Code: "QWEN_CONNECTION_CLOSED", Message: "translation connection closed before completion"})
			}
			return
		}
		s.heard()
		if e.Code != "" || e.Type == "error" || e.Type == "conversation.item.input_audio_transcription.failed" {
			failure := e.failure()
			if qwenHeardNoSpeech(failure.Message) && s.quitWithoutSpeech() {
				return
			}
			s.terminal(Event{Type: "error", Code: "QWEN_UPSTREAM_ERROR", Message: "Qwen translation service error", UpstreamCode: upstreamCode(failure.Code)})
			return
		}
		if !s.observe(e) {
			return
		}
		switch e.Type {
		case "conversation.item.input_audio_transcription.delta":
			if !s.accumulate(s.source, e.ItemID, e.Delta, "source_partial", "") {
				return
			}
		case "conversation.item.input_audio_transcription.completed":
			s.emit("source_final", e.Transcript, "")
			delete(s.source, e.ItemID)
		case "response.audio_transcript.delta", "response.text.delta":
			if !s.accumulate(s.translation, e.ItemID, e.Delta, "translation_partial", e.replyID()) {
				return
			}
		case "response.audio_transcript.done", "response.text.done":
			text := e.Transcript
			if text == "" {
				text = e.Text
			}
			if text == "" {
				text = s.translation[e.ItemID]
			}
			s.emit("translation_final", text, e.replyID())
			delete(s.translation, e.ItemID)
		case "response.audio.delta":
			raw, err := base64.StdEncoding.DecodeString(e.Delta)
			if err != nil {
				s.terminal(Event{Type: "error", Code: "QWEN_INVALID_AUDIO", Message: "translation returned invalid audio"})
				return
			}
			s.audioInProgress = true
			pcm := s.resampler.offer(raw)
			if len(pcm) > 0 {
				s.deliver(Event{Type: "tts_audio", Binary: pcm, ReplyID: e.replyID()})
			}
		case "response.audio.done":
			if len(s.resampler.tail)%2 != 0 {
				s.terminal(Event{Type: "error", Code: "QWEN_INVALID_AUDIO", Message: "translation returned truncated audio"})
				return
			}
			s.resampler = pcm24To16{}
			s.audioInProgress = false
		case "response.done":
			// It is only for the log: an unusual one must not end the translation.
			var used qwenUsage
			if json.Unmarshal(e.Response.Usage, &used) == nil && used != (qwenUsage{}) {
				s.endMu.Lock()
				s.usage = used
				s.endMu.Unlock()
			}
			if e.Response.Status != "completed" {
				s.terminal(Event{Type: "error", Code: "QWEN_RESPONSE_FAILED", Message: "translation response did not complete"})
				return
			}
			// A response is one utterance, NOT the end of the WebSocket session.
		case "session.finished":
			if s.audioInProgress || len(s.resampler.tail)%2 != 0 {
				s.terminal(Event{Type: "error", Code: "QWEN_INVALID_AUDIO", Message: "translation ended before audio completion"})
				return
			}
			s.terminal(Event{Type: "finished"})
			return
		}
		for _, completed := range completions.consume(e) {
			s.deliver(completed)
		}
		s.heard()
		s.handled()
	}
}
func (s *qwenSession) accumulate(store map[string]string, id, delta, kind, replyID string) bool {
	if id == "" || len(store) > 128 || len(store[id])+len(delta) > 128*1024 {
		s.terminal(Event{Type: "error", Code: "QWEN_EVENT_LIMIT", Message: "translation event exceeded safe bounds"})
		return false
	}
	store[id] += delta
	s.emit(kind, store[id], replyID)
	return true
}
func (s *qwenSession) emit(kind, text, replyID string) {
	if strings.TrimSpace(text) != "" {
		s.deliver(Event{Type: kind, Message: text, ReplyID: replyID})
	}
}

// Streaming 24k->16k linear resampling. Preserve partial samples and phase across
// arbitrary WebSocket audio chunks instead of dropping every chunk's remainder.
type pcm24To16 struct {
	tail  []byte
	phase int
}

func (r *pcm24To16) offer(input []byte) []byte {
	r.tail = append(r.tail, input...)
	n := len(r.tail) / 2
	var out []byte
	for r.phase/2+1 < n {
		i := r.phase / 2
		a := int32(int16(binary.LittleEndian.Uint16(r.tail[i*2:])))
		b := int32(int16(binary.LittleEndian.Uint16(r.tail[(i+1)*2:])))
		value := a
		if r.phase%2 == 1 {
			value = (a + b) / 2
		}
		out = binary.LittleEndian.AppendUint16(out, uint16(int16(value)))
		r.phase += 3
	}
	consumed := r.phase / 2
	if consumed > n {
		consumed = n
	}
	r.tail = append([]byte(nil), r.tail[consumed*2:]...)
	r.phase -= consumed * 2
	return out
}
func resample24kTo16k(input []byte) []byte { var r pcm24To16; return r.offer(input) }
