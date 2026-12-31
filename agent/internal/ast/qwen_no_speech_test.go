package ast

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const noSpeechReason = "no semantic result after merged audio exceeded 60s"

// noisyProvider ends its first connections the way Qwen does after a minute of
// noise, and translates on the one after that.
type noisyProvider struct {
	quits  int  // connections that end for lack of speech
	event  bool // it says so in an error event, not only when closing
	refuse bool // later connections are refused
	frames int  // audio a connection takes before it ends

	dials  atomic.Int32
	replay chan []byte // first byte of every frame the last connection got
}

func (p *noisyProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	dial := int(p.dials.Add(1))
	if p.refuse && dial > 1 {
		http.Error(w, "private detail", http.StatusTooManyRequests)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := r.Context()
	var message map[string]any
	if wsjson.Read(ctx, conn, &message) != nil || wsjson.Write(ctx, conn, configuredSession()) != nil {
		return
	}
	for frames := 0; ; {
		message = nil
		if wsjson.Read(ctx, conn, &message) != nil {
			return
		}
		switch message["type"] {
		case "input_audio_buffer.append":
			frames++
			if dial > p.quits {
				raw, _ := base64.StdEncoding.DecodeString(message["audio"].(string))
				p.replay <- raw[:1]
				continue
			}
			if frames < p.frames {
				continue
			}
			if p.event {
				_ = wsjson.Write(ctx, conn, map[string]any{"type": "error", "error": map[string]string{"code": "internal_error", "message": noSpeechReason}})
			}
			_ = conn.Close(websocket.StatusInvalidFramePayloadData, noSpeechReason)
			return
		case "session.finish":
			_ = wsjson.Write(ctx, conn, map[string]any{"type": "response.audio_transcript.done", "item_id": "a", "response_id": "r", "transcript": "Hello"})
			// Every report holds the total so far.
			for used := 1; used <= 2; used++ {
				_ = wsjson.Write(ctx, conn, map[string]any{"type": "response.done", "response": map[string]any{"id": "r", "status": "completed", "usage": map[string]any{
					"input_tokens_details": map[string]int{"text_tokens": 20, "audio_tokens": 27 * used}, "output_tokens_details": map[string]int{"text_tokens": 2 * used, "audio_tokens": 7 * used}}}})
			}
			_ = wsjson.Write(ctx, conn, map[string]string{"type": "session.finished"})
		}
	}
}

func (p *noisyProvider) start(t *testing.T, ctx context.Context) (Session, chan Event) {
	t.Helper()
	server := httptest.NewTLSServer(p)
	t.Cleanup(server.Close)
	sink := qwenTestSink{make(chan Event, 64)}
	client := qwenClient{apiKey: "test", host: strings.TrimPrefix(server.URL, "https://"), httpClient: server.Client()}
	session, err := client.Start(ctx, StartRequest{TargetLanguage: "en"}, sink)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session, sink.events
}

func frame(n int) []byte { return bytes.Repeat([]byte{byte(n)}, 2560) }

// In a noisy room nobody may say a word for a minute. The provider then hangs
// up; the listener must not notice, and what was just said must not be lost.
func TestQwenGoesOnAfterAMinuteOfNoise(t *testing.T) {
	short := qwenNoSpeechAfter
	qwenNoSpeechAfter = 0
	defer func() { qwenNoSpeechAfter = short }()
	for name, event := range map[string]bool{"closed": false, "error event": true} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			provider := &noisyProvider{quits: 2, event: event, frames: 60, replay: make(chan []byte, 512)}
			session, events := provider.start(t, ctx)
			const sent = 200
			for n := 1; n <= sent; n++ {
				if err := session.SendAudio(ctx, frame(n)); err != nil {
					t.Fatalf("frame %d: %v", n, err)
				}
				time.Sleep(time.Millisecond)
			}
			if err := session.Finish(ctx); err != nil {
				t.Fatal(err)
			}
			var kinds []string
			for done := false; !done; {
				select {
				case e := <-events:
					if e.Type == "error" {
						t.Fatalf("the listener saw %+v", e)
					}
					kinds = append(kinds, e.Type)
					done = e.Type == "finished"
				case <-ctx.Done():
					t.Fatalf("not finished, saw %v", kinds)
				}
			}
			if got := strings.Join(kinds, " "); got != "provider_renewed provider_renewed translation_final finished" {
				t.Errorf("events: %s", got)
			}
			if used := session.(UsageReporter).Usage(); used != (Usage{Connections: 3, AudioInTokens: 54, AudioOutTokens: 14, TextOutTokens: 4}) {
				t.Errorf("usage = %+v", used)
			}
			if dials := provider.dials.Load(); dials != 3 {
				t.Errorf("%d connections, want 3", dials)
			}
			// Everything the last connection got is in order and without a gap,
			// up to the last frame, and starts a little before the cut.
			close(provider.replay)
			var got []byte
			for b := range provider.replay {
				got = append(got, b...)
			}
			if len(got) == 0 || got[len(got)-1] != byte(sent) {
				t.Fatalf("the last connection got %d frames, ending wrong", len(got))
			}
			for i := 1; i < len(got); i++ {
				if got[i] != got[i-1]+1 {
					t.Fatalf("gap after frame %d", got[i-1])
				}
			}
			if len(got) < sent-2*60+qwenReplayFrames/2 {
				t.Errorf("only %d frames, the audio before the cut was not sent again", len(got))
			}
		})
	}
}

// When going on is not possible the app hears the error it already recovers from.
func TestQwenTellsTheAppWhenItCannotGoOn(t *testing.T) {
	short := qwenNoSpeechAfter
	defer func() { qwenNoSpeechAfter = short }()
	for name, test := range map[string]struct {
		refuse bool
		after  time.Duration
		dials  int32
	}{
		"refused":  {refuse: true, dials: 2},
		"too soon": {after: time.Minute, dials: 1},
	} {
		t.Run(name, func(t *testing.T) {
			qwenNoSpeechAfter = test.after
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			provider := &noisyProvider{quits: 9, refuse: test.refuse, frames: 5, replay: make(chan []byte, 64)}
			session, events := provider.start(t, ctx)
			var err error
			for n := 1; n <= 100 && err == nil; n++ {
				err = session.SendAudio(ctx, frame(n))
				time.Sleep(time.Millisecond)
			}
			if err == nil {
				t.Error("audio still accepted")
			}
			select {
			case e := <-events:
				if e.Type != "error" || e.Code != "QWEN_CONNECTION_CLOSED" {
					t.Errorf("event = %+v", e)
				}
			case <-ctx.Done():
				t.Error("nobody told the app")
			}
			if dials := provider.dials.Load(); dials != test.dials {
				t.Errorf("%d connections, want %d", dials, test.dials)
			}
		})
	}
}

// The speaker lets go just when the provider gives up: the end of the audio is
// translated on a new connection.
func TestQwenFinishAfterAMinuteOfNoise(t *testing.T) {
	short := qwenNoSpeechAfter
	qwenNoSpeechAfter = 0
	defer func() { qwenNoSpeechAfter = short }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	provider := &noisyProvider{quits: 1, frames: 5, replay: make(chan []byte, 64)}
	session, events := provider.start(t, ctx)
	for n := 1; n <= 5; n++ {
		if err := session.SendAudio(ctx, frame(n)); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	if err := session.Finish(ctx); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case e := <-events:
			if e.Type == "error" {
				t.Fatalf("event = %+v", e)
			}
			if e.Type == "finished" {
				if len(provider.replay) != 5 {
					t.Errorf("%d frames sent again, want 5", len(provider.replay))
				}
				return
			}
		case <-ctx.Done():
			t.Fatal("never finished")
		}
	}
}

func TestQwenReadsTheCodeInsideAnError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for body, want := range map[string]QwenError{
		`{"type":"error","error":{"code":"limit_requests","message":"private detail"}}`: {Code: QwenRateLimited, Upstream: "limit_requests"},
		`{"type":"error","error":{"code":"invalid_value","message":"private detail"}}`:  {Code: "QWEN_SESSION_REJECTED", Upstream: "invalid_value"},
		`{"code":"AccessDenied.Unpurchased","message":"private detail"}`:                {Code: "QWEN_SESSION_REJECTED", Upstream: "AccessDenied.Unpurchased"},
		`{"type":"error","error":"private detail"}`:                                     {Code: "QWEN_SESSION_REJECTED"},
		`{"type":"error","error":{"code":"with a secret sentence","message":"x"}}`:      {Code: "QWEN_SESSION_REJECTED"},
	} {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer conn.CloseNow()
			_, _, _ = conn.Read(ctx)
			_ = conn.Write(ctx, websocket.MessageText, []byte(body))
			_, _, _ = conn.Read(ctx)
		}))
		client := qwenClient{apiKey: "test", host: strings.TrimPrefix(server.URL, "https://"), httpClient: server.Client()}
		_, err := client.Start(ctx, StartRequest{TargetLanguage: "en"}, discardSink{})
		if err != want {
			t.Errorf("%s: %#v, want %#v", body, err, want)
		}
		server.Close()
	}
}

// The audio can fail to go out just before Qwen's reason for hanging up is
// read. Deciding too early would end the translation instead of renewing it.
func TestAFailedWriteWaitsForTheReason(t *testing.T) {
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	for name, test := range map[string]struct {
		ctx      context.Context
		end      func(*qwenSession)
		noSpeech bool
		atMost   time.Duration
	}{
		"no speech":       {context.Background(), func(s *qwenSession) { s.quitWithoutSpeech(); close(s.done) }, true, qwenEndWait},
		"another reason":  {context.Background(), func(s *qwenSession) { close(s.done) }, false, qwenEndWait},
		"no reason":       {context.Background(), func(*qwenSession) {}, false, 3 * qwenEndWait},
		"the client left": {gone, func(*qwenSession) {}, false, qwenEndWait / 2},
	} {
		t.Run(name, func(t *testing.T) {
			session := &qwenSession{done: make(chan struct{}), renewable: true}
			began := time.Now()
			time.AfterFunc(50*time.Millisecond, func() { test.end(session) })
			if got := session.endsWithoutSpeech(test.ctx); got != test.noSpeech {
				t.Errorf("no speech = %v", got)
			}
			if took := time.Since(began); took > test.atMost {
				t.Errorf("took %v", took)
			}
		})
	}
}
