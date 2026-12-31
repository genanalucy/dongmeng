package ast

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Qwen hangs up when it understood nothing in a minute of sound, for example
// next to a loudspeaker or in a train. Its documentation asks for a new
// connection. qwenSteadySession opens one the moment there is audio again, so
// the client neither reconnects nor notices. Anything Qwen did understand
// starts its minute afresh, so no sentence is translated twice.

const (
	// The last four seconds go to the new connection as well: somebody may
	// just have started to speak.
	qwenReplayFrames = 50
	// The client's audio waits meanwhile. This must stay below what the
	// server's queue can hold.
	qwenRenewWithin = 8 * time.Second
	// How long the end of a connection may take to follow a failed write.
	qwenEndWait = 500 * time.Millisecond
)

// A connection that ends sooner than this did not hear a minute of noise, and
// a new one would end the same way. It is a variable for the tests only.
var qwenNoSpeechAfter = 20 * time.Second

var errQwenNoSpeech = errors.New("qwen heard no speech")

func qwenHeardNoSpeech(message string) bool {
	return strings.Contains(strings.ToLower(message), "no semantic result")
}

func qwenClosedForNoSpeech(err error) bool {
	var closed websocket.CloseError
	return errors.As(err, &closed) && qwenHeardNoSpeech(closed.Reason)
}

type qwenErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// failure returns what an error event says. Qwen puts it inside "error" and,
// when it refuses the account, at the top level.
func (e qwenEvent) failure() qwenErrorDetail {
	var inner, outer qwenErrorDetail
	_ = json.Unmarshal(e.Error, &inner)
	outer.Code = e.Code
	_ = json.Unmarshal(e.Message, &outer.Message)
	if outer.Code == "" {
		outer.Code = inner.Code
	}
	if outer.Message == "" {
		outer.Message = inner.Message
	}
	return outer
}

// upstreamCode lets a provider's error code into the log, never its sentences.
func upstreamCode(code string) string {
	if len(code) > 64 {
		return ""
	}
	for _, r := range code {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return ""
		}
	}
	return code
}

type qwenSteadySession struct {
	client  qwenClient
	request StartRequest
	sink    EventSink
	ctx     context.Context
	cancel  context.CancelFunc
	until   time.Time

	turn   sync.Mutex // one SendAudio, Finish or renewal at a time
	recent [][]byte

	mu      sync.Mutex // guards the rest, never held for long
	current *qwenSession
	turnNow *qwenTurn // on a kept connection only
	used    Usage     // by the connections before it
}

func (s *qwenSteadySession) session() *qwenSession {
	session, _ := s.now()
	return session
}

func (s *qwenSteadySession) now() (*qwenSession, *qwenTurn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current, s.turnNow
}

func (s *qwenSteadySession) finish(ctx context.Context) error {
	session, turn := s.now()
	if turn != nil {
		return session.endTurn(ctx, turn)
	}
	return session.Finish(ctx)
}

func (s *qwenSteadySession) SendAudio(ctx context.Context, pcm []byte) error {
	s.turn.Lock()
	defer s.turn.Unlock()
	if len(pcm)%2 != 0 {
		return QwenError{Code: "QWEN_INVALID_PCM"}
	}
	if len(s.recent) == qwenReplayFrames {
		copy(s.recent, s.recent[1:])
		s.recent = s.recent[:qwenReplayFrames-1]
	}
	s.recent = append(s.recent, pcm)
	session := s.session()
	if !session.endedWithoutSpeech() {
		err := session.SendAudio(ctx, pcm)
		if err == nil || !session.endsWithoutSpeech(ctx) {
			return err
		}
	}
	return s.renew(ctx)
}

func (s *qwenSteadySession) Finish(ctx context.Context) error {
	s.turn.Lock()
	defer s.turn.Unlock()
	err := s.finish(ctx)
	if !errors.Is(err, errQwenNoSpeech) {
		return err
	}
	if err := s.renew(ctx); err != nil {
		return err
	}
	return s.finish(ctx)
}

func (s *qwenSteadySession) Close() error {
	s.cancel()
	session, turn := s.now()
	if turn != nil {
		return session.leave(turn)
	}
	return session.Close()
}

// Usage adds up every connection of the session.
func (s *qwenSteadySession) Usage() Usage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.used.plus(s.current, s.turnNow)
}

func (u Usage) plus(session *qwenSession, turn *qwenTurn) Usage {
	session.turnMu.Lock()
	defer session.turnMu.Unlock()
	session.endMu.Lock()
	defer session.endMu.Unlock()
	used, connections := session.usage, 1
	if turn != nil {
		if turn.over {
			used = turn.used
		}
		used, connections = used.since(turn.before), turn.opened
	}
	u.Connections += connections
	u.AudioInTokens += used.Input.Audio
	u.AudioOutTokens += used.Output.Audio
	u.TextOutTokens += used.Output.Text
	return u
}

// renew replaces a connection that ended for lack of speech and sends the
// latest audio again. When that fails the client gets the error after which it
// connects again by itself.
func (s *qwenSteadySession) renew(ctx context.Context) error {
	giveUp := func(err error) error {
		if s.ctx.Err() == nil {
			s.sink.Emit(Event{Type: "error", Code: "QWEN_CONNECTION_CLOSED", Message: "translation connection closed before completion"})
		}
		return err
	}
	old := s.session()
	if time.Since(old.readyAt) < qwenNoSpeechAfter || !time.Now().Before(s.until) {
		return giveUp(errQwenNoSpeech)
	}
	next, turn, err := s.client.connect(s.ctx, s.request, s.sink, qwenRenewWithin, time.Until(s.until))
	if err != nil {
		return giveUp(err)
	}
	s.mu.Lock()
	s.used = s.used.plus(s.current, s.turnNow)
	s.current, s.turnNow = next, turn
	s.mu.Unlock()
	if s.ctx.Err() != nil { // Close came first and saw only the old one.
		_ = next.Close()
		return s.ctx.Err()
	}
	s.sink.Emit(Event{Type: "provider_renewed"})
	for _, pcm := range s.recent {
		if err := next.SendAudio(ctx, pcm); err != nil {
			if next.endsWithoutSpeech(ctx) {
				return giveUp(err)
			}
			return err // the connection reports its own end
		}
	}
	return nil
}

// quitWithoutSpeech marks a connection that Qwen gave up on. After the client
// finished it is an ordinary failure, because an answer is still due.
func (s *qwenSession) quitWithoutSpeech() bool {
	s.endMu.Lock()
	defer s.endMu.Unlock()
	if !s.renewable || s.finishing {
		return false
	}
	s.noSpeech = true
	return true
}

func (s *qwenSession) endedWithoutSpeech() bool {
	s.endMu.Lock()
	defer s.endMu.Unlock()
	return s.noSpeech
}

// endsWithoutSpeech waits for the reason why a write failed.
func (s *qwenSession) endsWithoutSpeech(ctx context.Context) bool {
	late := time.NewTimer(qwenEndWait)
	defer late.Stop()
	select {
	case <-s.done:
	case <-late.C:
	case <-ctx.Done():
	}
	return s.endedWithoutSpeech()
}
