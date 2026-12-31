package server

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"translator-agent/internal/ast"
)

// The first log line loads the time zone, which takes Windows up to two seconds
// on a busy machine. Load it before a test starts to count the time.
func TestMain(m *testing.M) {
	_ = time.Now().Format(time.RFC3339)
	os.Exit(m.Run())
}

func shorten(t *testing.T, value *time.Duration, to time.Duration) {
	t.Helper()
	before := *value
	*value = to
	t.Cleanup(func() { *value = before })
}

// A client that lost its network neither reads nor answers.
func TestSilentClientIsLetGo(t *testing.T) {
	shorten(t, &clientPingEvery, 20*time.Millisecond)
	shorten(t, &clientPingWait, 100*time.Millisecond)
	provider := &slowProvider{}
	agent, url := drainFixture(t, provider)
	speak(t, url, 1)
	expectSessionClosed(t, &provider.sessions[0].fakeSession)
	deadline := time.Now().Add(time.Second)
	for {
		agent.drain.mu.Lock()
		active := agent.drain.active
		agent.drain.mu.Unlock()
		if active == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the connection is still counted")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Listening without talking is not silence: the client answers the pings.
func TestQuietClientStays(t *testing.T) {
	shorten(t, &clientPingEvery, 10*time.Millisecond)
	shorten(t, &clientPingWait, 200*time.Millisecond)
	_, url := drainFixture(t, &slowProvider{})
	conn := speak(t, url, 1)
	time.AfterFunc(600*time.Millisecond, func() {
		_ = conn.Write(context.Background(), websocket.MessageText, []byte(`{"type":"finish"}`))
	})
	if event := readEvent(t, conn); event.Message != "last words" {
		t.Fatalf("event = %#v", event)
	}
}

type brokenProvider struct{ tellsToo bool }

type brokenSession struct {
	fakeSession
	sink     ast.EventSink
	tellsToo bool
}

func (p brokenProvider) Start(_ context.Context, _ ast.StartRequest, sink ast.EventSink) (ast.Session, error) {
	return &brokenSession{sink: sink, tellsToo: p.tellsToo}, nil
}

func (s *brokenSession) SendAudio(context.Context, []byte) error {
	if s.tellsToo {
		go s.sink.Emit(ast.Event{Type: "error", Code: "QWEN_CONNECTION_CLOSED", Message: restartingMessage})
	}
	return errors.New("broken")
}

// The app reconnects on the error; without one it has to guess.
func TestClientAlwaysLearnsThatTheAudioWasNotSent(t *testing.T) {
	for _, tellsToo := range []bool{false, true} {
		_, url := drainFixture(t, brokenProvider{tellsToo})
		for range 50 {
			conn := speak(t, url, 5)
			event := readEvent(t, conn)
			if event.Type != "error" || event.Code != "VOLCENGINE_SESSION_FAILED" && !(tellsToo && event.Code == "QWEN_CONNECTION_CLOSED") {
				t.Fatalf("event = %#v", event)
			}
			_ = conn.CloseNow()
		}
	}
}

// Before the provider's hour is over the sentence is finished and the client
// asked to connect again, as in a restart.
func TestLongTranslationIsHandedOver(t *testing.T) {
	shorten(t, &connectionWindUp, 50*time.Millisecond)
	provider := &slowProvider{}
	_, url := drainFixture(t, provider)
	conn := speak(t, url, 7)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	text, voice := false, false
	for {
		kind, payload, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		voice = voice || kind == websocket.MessageBinary
		text = text || strings.Contains(string(payload), "last words")
		if strings.Contains(string(payload), restartingCode) {
			break
		}
	}
	if !text || !voice {
		t.Fatalf("text %v, voice %v before the handover", text, voice)
	}
	session := provider.sessions[0]
	session.mu.Lock()
	defer session.mu.Unlock()
	if len(session.audio) != 7 || session.finishCalls != 1 {
		t.Fatalf("frames %d, finishes %d", len(session.audio), session.finishCalls)
	}
}

// On a slow network the answer to a ping waits behind the audio.
func TestTalkingClientStaysWithoutAnsweringPings(t *testing.T) {
	shorten(t, &clientPingEvery, 20*time.Millisecond)
	shorten(t, &clientPingWait, 50*time.Millisecond)
	provider := &slowProvider{}
	_, url := drainFixture(t, provider)
	conn := speak(t, url, 1)
	for range 50 { // nothing reads, so nothing answers
		if err := conn.Write(context.Background(), websocket.MessageBinary, make([]byte, PCMFrameBytes)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	session := provider.sessions[0]
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.closed || len(session.audio) < 45 {
		t.Fatalf("closed %v after %d frames", session.closed, len(session.audio))
	}
}

// A client that ignores the last event does not keep its seat.
func TestServerHangsUpWhenTheClientDoesNot(t *testing.T) {
	shorten(t, &hangUpAfter, 50*time.Millisecond)
	_, url := drainFixture(t, brokenProvider{})
	conn := speak(t, url, 1)
	if event := readEvent(t, conn); event.Type != "error" {
		t.Fatalf("event = %#v", event)
	}
	expectConnectionClosed(t, conn)
}
