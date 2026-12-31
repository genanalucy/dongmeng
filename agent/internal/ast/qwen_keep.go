package ast

import (
	"context"
	"strings"
	"sync"
	"time"
)

// Qwen counts new connections: ten a minute for the whole account. Face to
// face every press of the microphone is a turn of its own, and quick back and
// forth used that up within one conversation. A kept connection serves the next
// turn of the same conversation into the same language instead of being closed.
//
// "session.finish" ends a connection, so a kept one ends a turn with silence:
// Qwen then closes the sentence by itself. The turn is over once everything it
// heard has its source text and its translation. Whenever that is not certain,
// the turn ends with "session.finish" as before and the connection is not kept.
//
// A connection of its own is still the better one: on a used one Qwen sometimes
// answers a sentence with nothing. So turns only share once a few connections
// were opened within a minute.

const (
	// Qwen ends a sentence after one second of silence, which it does not bill.
	qwenTurnSilence  = 1200 * time.Millisecond
	qwenSilenceFrame = 80 * time.Millisecond
	// A sentence is noticed a little after its audio was sent.
	qwenTurnSettles = 1500 * time.Millisecond
	// The source text and the translation of one sentence come in any order.
	qwenTurnQuiet = 300 * time.Millisecond
	// So long without anything new, and "session.finish" decides.
	qwenTurnStalls = 3 * time.Second
	// A touch this short may well contain no speech at all.
	qwenTouchFrames = 6
	// Longer turns are not face-to-face ones; they end the old way.
	qwenKeepTurnWithin = 2 * time.Minute
	// Connections end after an hour. Do not lend an old one.
	qwenKeepWithin = 30 * time.Minute
	// So many connections within a minute before turns share them: with two for
	// each direction and a few second tries that stays within ten.
	qwenKeepAfter = 3
	// Overlapping turns into the same language need one connection each.
	qwenKeepPerLanguage = 2
	// After a longer pause a connection is checked before it is used again.
	qwenKeepTrusted = 5 * time.Second
	qwenKeepCheck   = time.Second
)

// qwenKeepIdle is a variable for the tests only.
var qwenKeepIdle = time.Minute

// qwenKeeper holds connections between the turns of a conversation. The key
// contains the session, so nobody ever gets the connection of somebody else.
type qwenKeeper struct {
	mu     sync.Mutex
	idle   map[string][]*qwenSession
	after  int
	dialed []time.Time // the last of them, for busy
}

func newQwenKeeper() *qwenKeeper {
	return &qwenKeeper{idle: make(map[string][]*qwenSession), after: qwenKeepAfter}
}

// dials notes a new connection of any turn.
func (k *qwenKeeper) dials() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.dialed = append(k.dialed, time.Now())
	k.dialed = k.dialed[max(0, len(k.dialed)-k.after):]
}

// busy reports whether turns should share connections now.
func (k *qwenKeeper) busy() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.dialed) >= k.after && (k.after == 0 || time.Since(k.dialed[0]) < time.Minute)
}

func (k *qwenKeeper) put(s *qwenSession) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.forget(s.keepKey, s)
	if len(k.idle[s.keepKey]) >= qwenKeepPerLanguage || time.Since(s.readyAt) > qwenKeepWithin {
		go s.Close()
		return
	}
	k.idle[s.keepKey] = append(k.idle[s.keepKey], s)
	s.idleSince = time.Now()
	s.idleTimer = time.AfterFunc(qwenKeepIdle, func() {
		if k.remove(s) {
			_ = s.Close()
		}
	})
}

// remove reports whether s was still idle.
func (k *qwenKeeper) remove(s *qwenSession) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.forget(s.keepKey, s)
}

func (k *qwenKeeper) forget(key string, gone *qwenSession) (found bool) {
	var left []*qwenSession
	for _, s := range k.idle[key] {
		if s == gone {
			found = true
		} else if !s.closed() {
			left = append(left, s)
		}
	}
	if len(left) == 0 {
		delete(k.idle, key)
	} else {
		k.idle[key] = left
	}
	return found
}

// drop closes what is idle under key. When one connection broke, the others
// may be gone as well without anybody knowing, and the app tries only once more.
func (k *qwenKeeper) drop(key string) {
	k.mu.Lock()
	idle := k.idle[key]
	delete(k.idle, key)
	k.mu.Unlock()
	for _, s := range idle {
		s.idleTimer.Stop()
		_ = s.Close()
	}
}

// take lends a connection that is alive, the one used last first.
func (k *qwenKeeper) take(ctx context.Context, key string) *qwenSession {
	for ctx.Err() == nil {
		k.mu.Lock()
		all := k.idle[key]
		if len(all) == 0 {
			k.mu.Unlock()
			return nil
		}
		s := all[len(all)-1]
		k.forget(key, s)
		s.idleTimer.Stop()
		k.mu.Unlock()
		if !s.closed() && time.Since(s.idleSince) > qwenKeepTrusted {
			check, cancel := context.WithTimeout(ctx, qwenKeepCheck)
			err := s.conn.Ping(check)
			cancel()
			if err != nil {
				_ = s.Close()
			}
		}
		if !s.closed() {
			return s
		}
	}
	return nil
}

// qwenTurn is what one Start of the client asked for on a kept connection.
type qwenTurn struct {
	sink       EventSink // nil when nobody listens any more
	startedAt  time.Time
	base       time.Duration // audio on the connection before this turn
	frames     int
	finishedAt time.Time
	lastEvent  time.Time
	heard      map[string]*qwenHeard // by source item
	replies    map[string]string     // translation item to source item
	unsaid     bool                  // something heard came back without words
	over       bool                  // the connection is no longer this turn's
	opened     int                   // 1 when the connection was made for it
	before     qwenUsage
	used       qwenUsage // valid once over
}

type qwenHeard struct{ source, reply bool }

func (t *qwenTurn) settled() bool {
	for _, heard := range t.heard {
		if !heard.source || !heard.reply {
			return false
		}
	}
	return true
}

func (t *qwenTurn) hears(id string) *qwenHeard {
	if t.heard[id] == nil {
		t.heard[id] = &qwenHeard{}
	}
	return t.heard[id]
}

// connect lends a kept connection or opens one. Without a keeper the
// connection belongs to the client alone and turn is nil.
func (c qwenClient) connect(ctx context.Context, request StartRequest, sink EventSink, within, limit time.Duration) (*qwenSession, *qwenTurn, error) {
	if c.keeper == nil || request.SessionID == "" || !c.keeper.busy() {
		session, err := c.open(ctx, request, sink, within, limit)
		return session, nil, err
	}
	key := request.SessionID + "\x1f" + request.TargetLanguage
	if request.Mode == ModeSubtitles {
		key += "\x1f" + ModeSubtitles // such a connection never speaks
	}
	if session := c.keeper.take(ctx, key); session != nil {
		if turn := session.begin(sink, 0); turn != nil {
			return session, turn, nil
		}
	}
	// The connection outlives this client, but not while it is being opened.
	own, cancel := context.WithCancel(context.Background())
	stop := context.AfterFunc(ctx, cancel)
	session, err := c.openKept(own, request, sink, within, limit, key)
	if !stop() && err == nil {
		_ = session.Close()
		err = ctx.Err()
	}
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return session, session.turn, nil
}

func (s *qwenSession) closed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// begin hands the connection to a new turn, unless it ended meanwhile.
func (s *qwenSession) begin(sink EventSink, opened int) *qwenTurn {
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	if s.closed() {
		return nil
	}
	s.endMu.Lock()
	defer s.endMu.Unlock()
	s.finishing = false
	s.turn = &qwenTurn{sink: sink, startedAt: time.Now(), base: s.audioSent, opened: opened, before: s.usage,
		heard: make(map[string]*qwenHeard), replies: make(map[string]string)}
	return s.turn
}

// deliver hands an event to whoever listens now.
func (s *qwenSession) deliver(e Event) {
	sink := s.sink
	if s.keeper != nil {
		s.turnMu.Lock()
		sink = nil
		if s.turn != nil {
			sink = s.turn.sink
		}
		s.turnMu.Unlock()
	}
	if sink != nil {
		sink.Emit(e)
	}
}

// observe follows what Qwen still owes the current turn. It reports false when
// something of an earlier turn turns up: then nothing on this connection can be
// told apart any more. A turn that already has everything simply ends; any
// other gets the error after which the app sends its sentence again, on another
// connection.
func (s *qwenSession) observe(e qwenEvent) bool {
	if s.keeper == nil {
		return true
	}
	s.turnMu.Lock()
	turn := s.turn
	stray := false
	// Qwen announces a sentence like its translation, as "assistant". It comes
	// after the last translation of the turn before, but it is not a late part
	// of that: its speech has just begun.
	translation := e.Type == "conversation.item.created" && e.Item.Role == "assistant" && (turn == nil || turn.heard[e.Item.ID] == nil)
	if strings.HasPrefix(e.Type, "response.") || strings.HasPrefix(e.Type, "conversation.item.input_audio_transcription.") {
		stray = s.past[e.ItemID]
	}
	if translation {
		stray = s.past[e.PreviousItemID]
	}
	if turn == nil && strings.HasPrefix(e.Type, "response.audio") {
		stray = true
	}
	switch e.Type {
	case "input_audio_buffer.speech_started":
		s.tellsSpeech = true
		if turn == nil {
			stray = true
			break
		}
		if e.AudioStart != nil && turn.base > 0 && time.Duration(*e.AudioStart)*time.Millisecond <= turn.base-qwenTurnSilence {
			stray = true
			break
		}
		turn.hears(e.ItemID)
	case "conversation.item.input_audio_transcription.delta":
		if stray = stray || turn == nil; !stray {
			turn.hears(e.ItemID)
		}
	case "conversation.item.input_audio_transcription.completed":
		if stray = stray || turn == nil; !stray {
			turn.hears(e.ItemID).source = true
			turn.unsaid = turn.unsaid || strings.TrimSpace(e.Transcript) == ""
		}
	case "response.audio_transcript.done", "response.text.done":
		if turn != nil && !stray && strings.TrimSpace(e.Transcript+e.Text+s.translation[e.ItemID]) == "" {
			turn.unsaid = true
		}
	case "conversation.item.created":
		if turn != nil && !stray && translation {
			turn.replies[e.Item.ID] = e.PreviousItemID
		}
	case "response.done":
		if turn != nil {
			for _, output := range e.Response.Output {
				if source, known := turn.replies[output.ID]; known {
					turn.hears(source).reply = true
				}
			}
		}
	}
	s.handling = !stray
	complete := stray && turn != nil && !turn.finishedAt.IsZero() && len(turn.heard) > 0 && turn.settled() && !turn.unsaid
	s.turnMu.Unlock()
	if complete {
		s.terminal(Event{Type: "finished"})
	} else if stray {
		s.terminal(Event{Type: "error", Code: "QWEN_CONNECTION_CLOSED", Message: "translation connection closed before completion"})
	}
	return !stray
}

// handled says that everything an event brought was delivered. The turn must not
// end before: on a slow network the app may take long to accept it.
func (s *qwenSession) handled() {
	if s.keeper == nil {
		return
	}
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	s.handling = false
	if s.turn != nil {
		s.turn.lastEvent = time.Now()
	}
}

// endTurn asks for the rest of the turn without ending the connection.
func (s *qwenSession) endTurn(ctx context.Context, turn *qwenTurn) error {
	s.turnMu.Lock()
	if turn.over || !turn.finishedAt.IsZero() {
		s.turnMu.Unlock()
		return nil
	}
	turn.finishedAt = time.Now()
	long := time.Since(turn.startedAt) > qwenKeepTurnWithin
	nothing := turn.frames == 0
	s.turnMu.Unlock()
	if long {
		return s.Finish(ctx)
	}
	s.endMu.Lock()
	gone := s.noSpeech
	s.finishing = !gone
	s.endMu.Unlock()
	if gone {
		s.turnMu.Lock()
		turn.finishedAt = time.Time{}
		s.turnMu.Unlock()
		return errQwenNoSpeech
	}
	if nothing {
		s.giveBack(turn)
		return nil
	}
	// In packets like the client's: how large one may be is not documented.
	silence := make([]byte, qwenSilenceFrame.Milliseconds()*32)
	for sent := time.Duration(0); sent < qwenTurnSilence; sent += qwenSilenceFrame {
		if err := s.append(ctx, silence); err != nil {
			_ = s.Close()
			return err
		}
	}
	go s.awaitTurn(turn)
	return nil
}

func (s *qwenSession) awaitTurn(turn *qwenTurn) {
	every := time.NewTicker(50 * time.Millisecond)
	defer every.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-every.C:
		}
		s.turnMu.Lock()
		waited, quiet := time.Since(turn.finishedAt), time.Since(turn.lastEvent)
		if quiet > waited {
			quiet = waited
		}
		done, unsure, unsaid := false, false, turn.unsaid
		switch {
		case s.handling || waited < qwenTurnSettles:
		case len(turn.heard) == 0:
			// Nothing was said, or it was not noticed yet. Only believe the
			// first of a touch, on a connection that reports speech at all.
			done = turn.frames <= qwenTouchFrames && s.tellsSpeech && waited >= 2*qwenTurnSettles
			unsure = !done && (turn.frames > qwenTouchFrames || !s.tellsSpeech)
		case turn.settled():
			// On a used connection Qwen may answer a sentence with nothing at all
			// and add its words to the next answer. They must not reach the next turn.
			done = quiet >= qwenTurnQuiet && !turn.unsaid
			unsure = quiet >= qwenTurnQuiet && turn.unsaid
		default:
			unsure = quiet >= qwenTurnStalls
		}
		s.turnMu.Unlock()
		switch {
		case unsure && unsaid && turn.opened == 0:
			// "session.finish" does not bring the words either. On a connection
			// of its own the sentence works; the app sends it again.
			s.terminal(Event{Type: "error", Code: "QWEN_CONNECTION_CLOSED", Message: "translation connection closed before completion"})
			return
		case unsure:
			// The connection reports the rest and its own end.
			_ = s.Finish(s.ctx)
			return
		case done:
			s.giveBack(turn)
			return
		}
	}
}

// giveBack ends the turn and keeps its connection for the next one.
func (s *qwenSession) giveBack(turn *qwenTurn) {
	s.turnMu.Lock()
	if turn.over || s.closed() {
		s.turnMu.Unlock()
		return
	}
	turn.over = true
	s.endMu.Lock()
	turn.used = s.usage
	s.finishing = false
	s.endMu.Unlock()
	for source := range turn.heard {
		s.past[source] = true
	}
	for reply := range turn.replies {
		s.past[reply] = true
	}
	s.turn = nil
	sink := turn.sink
	s.turnMu.Unlock()
	s.keeper.put(s)
	if sink != nil {
		sink.Emit(Event{Type: "finished"})
	}
}

// leave is the client's goodbye. It may come before the turn was over.
func (s *qwenSession) leave(turn *qwenTurn) error {
	s.turnMu.Lock()
	if turn.over {
		s.turnMu.Unlock()
		return nil
	}
	// A microphone that was only touched should not cost a connection.
	touched := turn.frames <= qwenTouchFrames && turn.finishedAt.IsZero() && !s.closed()
	if touched {
		turn.sink = nil
	}
	s.turnMu.Unlock()
	if touched && s.endTurn(s.ctx, turn) == nil {
		return nil
	}
	return s.Close()
}

func (u qwenUsage) since(before qwenUsage) qwenUsage {
	u.Input.Audio -= before.Input.Audio
	u.Output.Audio -= before.Output.Audio
	u.Output.Text -= before.Output.Text
	return u
}
