package ast

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// hearingProvider ends a sentence after a second of silence, as Qwen's server
// VAD does, and translates it a little later. The first byte of a frame is the
// sentence it belongs to; 0 is silence.
type hearingProvider struct {
	limit  int32         // connections before it refuses, 0 for no limit
	answer time.Duration // from the end of a sentence to its translation
	late   byte          // this sentence is noticed long after it was said
	deaf   byte          // this one gets no answer before session.finish
	holds  byte          // answered with nothing on a used connection, its words come with the next one
	quits  time.Duration // hangs up this long after the first answer

	dead     atomic.Bool // the first deadUpTo connections end at the next audio
	deadUpTo atomic.Int32

	dials, finishes, open atomic.Int32
	textOnly              atomic.Int32 // connections that asked for no speech
}

func (p *hearingProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if dial := p.dials.Add(1); p.limit > 0 && dial > p.limit {
		http.Error(w, "limit", http.StatusTooManyRequests)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	p.open.Add(1)
	defer p.open.Add(-1)
	ctx := r.Context()
	var writing sync.Mutex
	write := func(event map[string]any) {
		writing.Lock()
		defer writing.Unlock()
		_ = wsjson.Write(ctx, conn, event)
	}
	var message map[string]any
	if wsjson.Read(ctx, conn, &message) != nil {
		return
	}
	language := message["session"].(map[string]any)["translation"].(map[string]any)["language"]
	configured := configuredSession()
	silent := len(message["session"].(map[string]any)["output_modalities"].([]any)) == 1
	if silent {
		// Nothing says that Qwen still names an output format then.
		p.textOnly.Add(1)
		delete(configured["session"].(map[string]any)["audio"].(map[string]any), "output")
	}
	write(configured)
	var answers sync.WaitGroup
	var reporting sync.Mutex
	used := 0 // the total so far, which never goes down
	last := ""
	held := ""
	// Qwen announces the sentence itself first, also as "assistant" and after
	// whatever came last on the connection: seen with the real one.
	hear := func(sentence byte, start int) {
		source := fmt.Sprintf("s%d", sentence)
		write(map[string]any{"type": "input_audio_buffer.speech_started", "item_id": source, "audio_start_ms": start})
		reporting.Lock()
		defer reporting.Unlock()
		write(map[string]any{"type": "conversation.item.created", "previous_item_id": last, "item": map[string]string{"id": source, "role": "assistant", "type": "message"}})
		last = source
	}
	var noticed atomic.Bool
	opened := p.dials.Load()
	translate := func(sentence byte, wait time.Duration) {
		source, reply, response := fmt.Sprintf("s%d", sentence), fmt.Sprintf("t%d", sentence), fmt.Sprintf("r%d", sentence)
		answers.Add(1)
		go func() {
			defer answers.Done()
			time.Sleep(wait)
			reporting.Lock()
			write(map[string]any{"type": "conversation.item.created", "previous_item_id": source, "item": map[string]string{"id": reply, "role": "assistant", "type": "message"}})
			last = reply
			reporting.Unlock()
			heard, words := fmt.Sprintf("source %d", sentence), fmt.Sprintf("%v %d", language, sentence)
			if words = held + words; sentence == p.holds && used > 0 {
				heard, words, held = "", "", words+" "
			}
			if silent {
				write(map[string]any{"type": "response.text.delta", "item_id": reply, "response_id": response, "delta": words})
				write(map[string]any{"type": "response.text.done", "item_id": reply, "response_id": response, "text": words})
			} else {
				write(map[string]any{"type": "response.audio_transcript.done", "item_id": reply, "response_id": response, "transcript": words})
			}
			reporting.Lock()
			used = max(used, 10*int(sentence))
			write(map[string]any{"type": "response.done", "response": map[string]any{"id": response, "status": "completed",
				"output": []map[string]string{{"id": reply, "role": "assistant", "type": "message"}},
				"usage":  map[string]any{"input_tokens_details": map[string]int{"audio_tokens": used}}}})
			reporting.Unlock()
			// The order of source and translation is not fixed.
			write(map[string]any{"type": "conversation.item.input_audio_transcription.completed", "item_id": source, "transcript": heard})
			if p.quits > 0 {
				time.Sleep(p.quits)
				_ = conn.CloseNow()
			}
		}()
	}
	var heard byte
	sent, quiet := 0, 0
	stop := func(wait time.Duration) {
		if heard == 0 {
			return
		}
		write(map[string]any{"type": "input_audio_buffer.speech_stopped", "item_id": fmt.Sprintf("s%d", heard), "audio_end_ms": sent})
		translate(heard, wait)
		heard = 0
	}
	for {
		message = nil
		if wsjson.Read(ctx, conn, &message) != nil {
			return
		}
		switch message["type"] {
		case "input_audio_buffer.append":
			if p.dead.Load() && opened <= p.deadUpTo.Load() {
				return
			}
			raw, _ := base64.StdEncoding.DecodeString(message["audio"].(string))
			for ; len(raw) >= 2560; raw = raw[2560:] {
				if raw[0] != 0 && raw[0] == p.late {
					if noticed.CompareAndSwap(false, true) {
						answers.Add(1)
						go func(start int) {
							defer answers.Done()
							time.Sleep(lateBy)
							hear(p.late, start)
							translate(p.late, 0)
						}(sent)
					}
				} else if raw[0] != 0 {
					if heard == 0 {
						heard = raw[0]
						hear(heard, sent)
					}
					quiet = 0
				} else if quiet += pcmFrameMs; quiet >= 1000 && heard != 0 && heard != p.deaf {
					stop(p.answer)
				}
				sent += pcmFrameMs
			}
		case "session.finish":
			p.finishes.Add(1)
			stop(p.answer)
			answers.Wait()
			write(map[string]any{"type": "session.finished"})
		}
	}
}

const (
	pcmFrameMs = 80
	lateBy     = 3500 * time.Millisecond
)

// saidTurn is what one press of the microphone brought back.
type saidTurn struct {
	translations []string
	err          string
}

// say is one press: a connection of its own to the agent, some audio, finish.
func say(ctx context.Context, client Client, conversation, language string, sentence byte, frames int) saidTurn {
	sink := qwenTestSink{make(chan Event, 64)}
	session, err := client.Start(ctx, StartRequest{SessionID: conversation, TargetLanguage: language}, sink)
	if err != nil {
		return saidTurn{err: err.Error()}
	}
	defer session.Close()
	for range frames {
		if err := session.SendAudio(ctx, frame(int(sentence))); err != nil {
			return saidTurn{err: err.Error()}
		}
	}
	if err := session.Finish(ctx); err != nil {
		return saidTurn{err: err.Error()}
	}
	var turn saidTurn
	for {
		select {
		case e := <-sink.events:
			switch e.Type {
			case "translation_final":
				turn.translations = append(turn.translations, e.Message)
			case "error":
				turn.err = e.Code
				return turn
			case "finished":
				return turn
			}
		case <-ctx.Done():
			turn.err = "never finished"
			return turn
		}
	}
}

func keepingClient(t *testing.T, provider *hearingProvider) Client {
	t.Helper()
	server := httptest.NewTLSServer(provider)
	t.Cleanup(server.Close)
	keeper := newQwenKeeper()
	keeper.after = 0
	t.Cleanup(func() {
		keeper.mu.Lock()
		defer keeper.mu.Unlock()
		for _, sessions := range keeper.idle {
			for _, s := range sessions {
				s.idleTimer.Stop()
				_ = s.Close()
			}
		}
	})
	return qwenClient{apiKey: "test", host: strings.TrimPrefix(server.URL, "https://"), httpClient: server.Client(), keeper: keeper}
}

// Two people talk quickly on one phone: 24 short sentences, the direction
// changes every time and the next one starts before the last is translated.
// The provider allows ten new connections a minute for everybody together.
func TestQuickTurnsStayWithinTheConnectionLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	provider := &hearingProvider{limit: 10, answer: 300 * time.Millisecond}
	client := keepingClient(t, provider)
	client.(qwenClient).keeper.after = qwenKeepAfter
	const turns = 24
	said := make([]saidTurn, turns+1)
	var all sync.WaitGroup
	for n := 1; n <= turns; n++ {
		all.Add(1)
		go func() {
			defer all.Done()
			said[n] = say(ctx, client, "one conversation", []string{"en", "fr"}[n%2], byte(n), 5)
		}()
		time.Sleep(500 * time.Millisecond)
	}
	all.Wait()
	lost := 0
	for n := 1; n <= turns; n++ {
		if want := fmt.Sprintf("%s %d", []string{"en", "fr"}[n%2], n); strings.Join(said[n].translations, "|") != want {
			lost++
			t.Logf("sentence %d: got %q %s, want %q", n, said[n].translations, said[n].err, want)
		}
	}
	if lost > 0 {
		t.Errorf("%d of %d sentences lost or mixed up, %d connections", lost, turns, provider.dials.Load())
	}
	t.Logf("%d connections for %d sentences", provider.dials.Load(), turns)
}

func expect(t *testing.T, name string, got saidTurn, translations ...string) {
	t.Helper()
	if got.err != "" || strings.Join(got.translations, "|") != strings.Join(translations, "|") {
		t.Errorf("%s: got %q %s, want %q", name, got.translations, got.err, translations)
	}
}

// When Qwen does not come back with a sentence, asking it to finish does, and
// that ends the connection. Nothing is lost, the next turn opens another one.
func TestATurnThatStallsStillGetsItsTranslation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	provider := &hearingProvider{deaf: 2}
	client := keepingClient(t, provider)
	expect(t, "first", say(ctx, client, "c", "en", 1, 5), "en 1")
	expect(t, "stalled", say(ctx, client, "c", "en", 2, 5), "en 2")
	expect(t, "after it", say(ctx, client, "c", "en", 3, 5), "en 3")
	if dials, finishes := provider.dials.Load(), provider.finishes.Load(); dials != 2 || finishes != 1 {
		t.Errorf("%d connections and %d finishes, want 2 and 1", dials, finishes)
	}
}

// Seen with the real Qwen: on a used connection it answered a sentence with
// nothing, and its words came out with the next one.
func TestASentenceWithoutAnAnswerIsNotLostOrMixedUp(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client := keepingClient(t, &hearingProvider{holds: 2})
	expect(t, "first", say(ctx, client, "c", "en", 1, 5), "en 1")
	if got := say(ctx, client, "c", "en", 2, 5); got.err != "QWEN_CONNECTION_CLOSED" || len(got.translations) > 0 {
		t.Errorf("without an answer: got %q %q", got.translations, got.err)
	}
	expect(t, "second try", say(ctx, client, "c", "en", 2, 5), "en 2")
	expect(t, "after it", say(ctx, client, "c", "en", 3, 5), "en 3")
}

// Somebody who speaks at an ordinary pace never gets a used connection.
func TestTurnsOnlyShareWhenManyConnectionsWereOpened(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	provider := &hearingProvider{}
	client := keepingClient(t, provider)
	keeper := client.(qwenClient).keeper
	keeper.after = 2
	for n, want := range []int32{1, 2, 3, 3} {
		expect(t, "turn", say(ctx, client, "c", "en", byte(n+1), 5), fmt.Sprintf("en %d", n+1))
		if dials := provider.dials.Load(); dials != want {
			t.Errorf("%d connections after turn %d, want %d", dials, n+1, want)
		}
	}
	keeper.mu.Lock()
	for i := range keeper.dialed {
		keeper.dialed[i] = keeper.dialed[i].Add(-time.Minute)
	}
	keeper.mu.Unlock()
	expect(t, "a minute later", say(ctx, client, "c", "en", 5, 5), "en 5")
	if dials := provider.dials.Load(); dials != 4 {
		t.Errorf("%d connections, want 4", dials)
	}
}

// Qwen notices a sentence very late. If it is long enough to be one, the turn
// waits for it. A mere touch does not wait, but what then turns up must never
// be shown as somebody else's sentence.
func TestALateSentenceNeverReachesTheNextTurn(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client := keepingClient(t, &hearingProvider{late: 2})
	expect(t, "first", say(ctx, client, "c", "en", 1, 5), "en 1")
	expect(t, "late sentence", say(ctx, client, "c", "en", 2, 10), "en 2")

	for _, answer := range []time.Duration{0, time.Second} {
		provider := &hearingProvider{late: 2, answer: answer}
		client = keepingClient(t, provider)
		expect(t, "first", say(ctx, client, "c", "en", 1, 5), "en 1")
		expect(t, "late touch", say(ctx, client, "c", "en", 2, 4))
		// It turns up during this one. When its own translation is not there
		// yet, the app hears the error after which it sends the sentence again.
		next := say(ctx, client, "c", "en", 3, 5)
		if answer == 0 {
			expect(t, "already translated", next, "en 3")
		} else if next.err != "QWEN_CONNECTION_CLOSED" || len(next.translations) != 0 {
			t.Errorf("the turn after a late touch got %q %s", next.translations, next.err)
		}
		expect(t, "again", say(ctx, client, "c", "en", 4, 5), "en 4")
		if dials := provider.dials.Load(); dials != 2 {
			t.Errorf("%d connections, want 2", dials)
		}
	}
}

func TestEachConversationHasItsOwnConnections(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	provider := &hearingProvider{}
	client := keepingClient(t, provider)
	expect(t, "one", say(ctx, client, "one", "en", 1, 5), "en 1")
	expect(t, "two", say(ctx, client, "two", "en", 2, 5), "en 2")
	expect(t, "other language", say(ctx, client, "one", "fr", 3, 5), "fr 3")
	if dials := provider.dials.Load(); dials != 3 {
		t.Errorf("%d connections, want 3", dials)
	}
	// Without a session nobody knows whose connection it is.
	expect(t, "nobody", say(ctx, client, "", "en", 4, 5), "en 4")
	expect(t, "nobody", say(ctx, client, "", "en", 5, 5), "en 5")
	if dials := provider.dials.Load(); dials != 5 {
		t.Errorf("%d connections, want 5", dials)
	}
}

// A finger that only brushes the microphone lets go again at once.
func TestATouchDoesNotCostAConnection(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	provider := &hearingProvider{}
	client := keepingClient(t, provider)
	expect(t, "first", say(ctx, client, "c", "en", 1, 5), "en 1")
	for _, frames := range []int{0, 2} {
		session, err := client.Start(ctx, StartRequest{SessionID: "c", TargetLanguage: "en"}, discardSink{})
		if err != nil {
			t.Fatal(err)
		}
		for range frames {
			if err := session.SendAudio(ctx, frame(0)); err != nil {
				t.Fatal(err)
			}
		}
		_ = session.Close()
		time.Sleep(3500 * time.Millisecond)
	}
	expect(t, "next", say(ctx, client, "c", "en", 2, 5), "en 2")
	if dials := provider.dials.Load(); dials != 1 {
		t.Errorf("%d connections, want 1", dials)
	}
}

// Somebody who leaves in the middle of a sentence must not leave it behind.
func TestAnAbandonedSentenceEndsItsConnection(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	provider := &hearingProvider{}
	client := keepingClient(t, provider)
	session, err := client.Start(ctx, StartRequest{SessionID: "c", TargetLanguage: "en"}, discardSink{})
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		if err := session.SendAudio(ctx, frame(1)); err != nil {
			t.Fatal(err)
		}
	}
	_ = session.Close()
	expect(t, "next", say(ctx, client, "c", "en", 2, 5), "en 2")
	if dials := provider.dials.Load(); dials != 2 {
		t.Errorf("%d connections, want 2", dials)
	}
}

func TestAKeptConnectionThatDiedIsReplaced(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	provider := &hearingProvider{quits: 1700 * time.Millisecond}
	client := keepingClient(t, provider)
	expect(t, "first", say(ctx, client, "c", "en", 1, 5), "en 1")
	time.Sleep(time.Second)
	expect(t, "next", say(ctx, client, "c", "en", 2, 5), "en 2")
	if dials := provider.dials.Load(); dials != 2 {
		t.Errorf("%d connections, want 2", dials)
	}
}

// A pause inside a turn makes two sentences of it. Both belong to the turn, and
// each turn only accounts for what it used itself.
func TestATurnWithAPauseAndItsUsage(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	provider := &hearingProvider{answer: 200 * time.Millisecond}
	client := keepingClient(t, provider)
	for turn, sentences := range [][]byte{{1, 2}, {3}} {
		sink := qwenTestSink{make(chan Event, 64)}
		session, err := client.Start(ctx, StartRequest{SessionID: "c", TargetLanguage: "en"}, sink)
		if err != nil {
			t.Fatal(err)
		}
		for _, sentence := range sentences {
			for range 5 {
				_ = session.SendAudio(ctx, frame(int(sentence)))
			}
			if len(sentences) > 1 {
				for range 13 {
					_ = session.SendAudio(ctx, frame(0))
				}
			}
		}
		if err := session.Finish(ctx); err != nil {
			t.Fatal(err)
		}
		finals, completed := 0, 0
		for done := false; !done; {
			select {
			case e := <-sink.events:
				switch e.Type {
				case "translation_final":
					finals++
				case "turn_completed":
					completed++
				case "error":
					t.Fatalf("turn %d: %s", turn, e.Code)
				}
				done = e.Type == "finished"
			case <-ctx.Done():
				t.Fatalf("turn %d never finished", turn)
			}
		}
		_ = session.Close()
		if finals != len(sentences) || completed != len(sentences) {
			t.Errorf("turn %d: %d translations and %d completed sentences, want %d", turn, finals, completed, len(sentences))
		}
		// The fake reports ten times the sentence as the total so far.
		want := []Usage{{Connections: 1, AudioInTokens: 20}, {Connections: 0, AudioInTokens: 10}}[turn]
		if used := session.(UsageReporter).Usage(); used != want {
			t.Errorf("turn %d used %+v, want %+v", turn, used, want)
		}
	}
}

func TestAKeptConnectionIsClosedAfterAWhile(t *testing.T) {
	idle := qwenKeepIdle
	qwenKeepIdle = 300 * time.Millisecond
	defer func() { qwenKeepIdle = idle }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	provider := &hearingProvider{}
	client := keepingClient(t, provider)
	expect(t, "first", say(ctx, client, "c", "en", 1, 5), "en 1")
	if provider.open.Load() != 1 {
		t.Error("the connection was not kept")
	}
	for provider.open.Load() != 0 {
		if ctx.Err() != nil {
			t.Fatal("the connection stayed open")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if left := len(client.(qwenClient).keeper.idle); left != 0 {
		t.Errorf("%d conversations still remembered", left)
	}
}

// The network between the agent and Qwen fails while nobody speaks: every kept
// connection is gone and nobody knows yet. The app sends its sentence again
// only once, so that second try must not get another dead one.
func TestTheSecondTryGetsANewConnection(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	provider := &hearingProvider{answer: 300 * time.Millisecond}
	client := keepingClient(t, provider)
	var both sync.WaitGroup
	for n := 1; n <= 2; n++ {
		both.Add(1)
		go func() {
			defer both.Done()
			expect(t, "before", say(ctx, client, "c", "en", byte(n), 5), fmt.Sprintf("en %d", n))
		}()
	}
	both.Wait()
	if dials := provider.dials.Load(); dials != 2 {
		t.Fatalf("%d connections, want 2", dials)
	}
	provider.deadUpTo.Store(2)
	provider.dead.Store(true)
	if first := say(ctx, client, "c", "en", 3, 5); first.err == "" {
		t.Error("the dead connection was not used")
	}
	expect(t, "second try", say(ctx, client, "c", "en", 3, 5), "en 3")
}

// slowSink is an app on a slow network: it takes a while to accept an event.
type slowSink struct {
	mu    sync.Mutex
	kinds []string
}

func (s *slowSink) Emit(e Event) {
	if e.Type == "source_final" {
		time.Sleep(2500 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kinds = append(s.kinds, e.Type)
}

// The app saves a sentence when it hears "turn_completed" and hangs up at
// "finished". However slowly it listens, that order must hold.
func TestASlowAppStillHearsEverythingBeforeTheEnd(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client := keepingClient(t, &hearingProvider{})
	sink := &slowSink{}
	session, err := client.Start(ctx, StartRequest{SessionID: "c", TargetLanguage: "en"}, sink)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for range 5 {
		_ = session.SendAudio(ctx, frame(1))
	}
	if err := session.Finish(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * time.Second)
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if got := strings.Join(sink.kinds, " "); got != "translation_final source_final turn_completed finished" {
		t.Errorf("the app heard: %s", got)
	}
}
