package server

import (
	"sync"
	"time"

	"translator-agent/internal/ast"
)

// maxTimedReplies bounds what one connection remembers about its sentences.
const maxTimedReplies = 32

// turnTiming measures how long a listener waits: for the text and for the
// voice. It only keeps times, never what was said.
//
// The provider does not say when somebody stopped talking. heard is the first
// recognised word of a sentence, sourceDone its complete transcript, and
// finish the moment the app said that the speaker let go of the button.
type turnTiming struct {
	mu      sync.Mutex
	report  func(attrs ...any)
	sources []*timedSource
	replies map[string]*timedReply
	order   []string
	finish  time.Time
}

type timedSource struct {
	heard, done time.Time
	taken       bool // a reply measures from it
}

type timedReply struct {
	source           *timedSource
	text, done, tone time.Time
	reported         bool
}

func newTurnTiming(report func(attrs ...any)) *turnTiming {
	return &turnTiming{report: report, replies: make(map[string]*timedReply)}
}

func (t *turnTiming) finished(now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.finish = now
}

func (t *turnTiming) observe(event ast.Event, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch event.Type {
	case "source_partial", "source_final":
		source := t.openSource(now)
		if event.Type == "source_final" {
			source.done = now
		}
	case "translation_partial", "translation_final":
		reply := t.replies[event.ReplyID]
		// Without an id a new text after a finished one is the next sentence.
		if reply == nil || (event.ReplyID == "" && !reply.done.IsZero()) {
			t.close(reply)
			reply = t.openReply(event.ReplyID)
		}
		if reply.text.IsZero() {
			reply.text = now
		}
		if event.Type == "translation_final" && reply.done.IsZero() {
			reply.done = now
		}
		t.closeIfComplete(reply)
	case "tts_audio":
		reply := t.replies[event.ReplyID]
		if reply == nil && event.ReplyID != "" {
			reply = t.openReply(event.ReplyID)
		} else if reply == nil && len(t.order) > 0 {
			// A voice without an id belongs to the latest sentence.
			reply = t.replies[t.order[len(t.order)-1]]
		}
		if reply == nil {
			return
		}
		if reply.tone.IsZero() {
			reply.tone = now
		}
		t.closeIfComplete(reply)
	}
}

// end reports sentences that never got both their text and their voice.
func (t *turnTiming) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, id := range t.order {
		t.close(t.replies[id])
	}
}

func (t *turnTiming) openSource(now time.Time) *timedSource {
	if n := len(t.sources); n > 0 && t.sources[n-1].done.IsZero() {
		return t.sources[n-1]
	}
	source := &timedSource{heard: now}
	t.sources = append(t.sources, source)
	if len(t.sources) > maxTimedReplies {
		t.sources = t.sources[1:]
	}
	return source
}

func (t *turnTiming) openReply(id string) *timedReply {
	if _, known := t.replies[id]; !known {
		t.order = append(t.order, id)
	}
	reply := &timedReply{}
	// Replies come in the order the sentences were spoken.
	// The first words of a translation can come before the sentence is over.
	for _, source := range t.sources {
		if !source.taken {
			source.taken = true
			reply.source = source
			break
		}
	}
	t.replies[id] = reply
	if len(t.order) > maxTimedReplies {
		t.close(t.replies[t.order[0]])
		delete(t.replies, t.order[0])
		t.order = t.order[1:]
	}
	return reply
}

func (t *turnTiming) closeIfComplete(reply *timedReply) {
	if !reply.done.IsZero() && !reply.tone.IsZero() {
		t.close(reply)
	}
}

func (t *turnTiming) close(reply *timedReply) {
	if reply == nil || reply.reported {
		return
	}
	reply.reported = true
	var attrs []any
	add := func(name string, from, to time.Time) {
		if !from.IsZero() && !to.IsZero() {
			attrs = append(attrs, name, to.Sub(from).Milliseconds())
		}
	}
	if source := reply.source; source != nil {
		add("heard_to_text_ms", source.heard, reply.text)
		add("heard_to_voice_ms", source.heard, reply.tone)
		add("source_done_to_text_done_ms", source.done, reply.done)
	}
	if !t.finish.IsZero() && reply.done.After(t.finish) {
		add("finish_to_text_done_ms", t.finish, reply.done)
		// Negative when the voice had already started while they talked.
		add("finish_to_voice_ms", t.finish, reply.tone)
	}
	if len(attrs) > 0 {
		t.report(attrs...)
	}
}
