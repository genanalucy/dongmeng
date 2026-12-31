package server

import (
	"context"
	"testing"
	"time"

	"github.com/coder/websocket"

	"translator-agent/internal/ast"
)

// chattyProvider has a lot to say at once, as after a network break: the app
// sent everything it had kept, and the translation of it comes back together.
type chattyProvider struct{ chunks int }

type chattySession struct {
	fakeSession
	sink   ast.EventSink
	chunks int
}

func (p chattyProvider) Start(_ context.Context, _ ast.StartRequest, sink ast.EventSink) (ast.Session, error) {
	return &chattySession{sink: sink, chunks: p.chunks}, nil
}

func (s *chattySession) SendAudio(context.Context, []byte) error {
	go func() {
		for range s.chunks {
			s.sink.Emit(ast.Event{Type: "tts_audio", Binary: make([]byte, 6400), ReplyID: "a"})
		}
		s.sink.Emit(ast.Event{Type: "finished"})
	}()
	return nil
}

// A phone that takes nothing for a moment gets the rest afterwards.
func TestStalledClientGetsEverythingAfterwards(t *testing.T) {
	const chunks = 1500 // five minutes of speech: more than the sockets hold
	_, url := drainFixture(t, chattyProvider{chunks})
	conn := speak(t, url, 1)
	time.Sleep(3 * connectionDrainBudget)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for got := 0; ; {
		kind, payload, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("lost the connection after %d of %d pieces: %v", got, chunks, err)
		}
		if kind == websocket.MessageBinary {
			got++
		} else if string(payload) == `{"type":"finished"}`+"\n" || string(payload) == `{"type":"finished"}` {
			if got != chunks {
				t.Fatalf("got %d of %d pieces", got, chunks)
			}
			return
		}
	}
}

// One that takes nothing any more is let go, and does not hold up a restart.
func TestClientThatTakesNothingIsLetGo(t *testing.T) {
	shorten(t, &clientWriteWait, 300*time.Millisecond)
	agent, url := drainFixture(t, chattyProvider{1500})
	speak(t, url, 1)
	waitForNobody(t, agent, 3*time.Second)
}

func TestStalledClientDoesNotHoldUpTheCutOff(t *testing.T) {
	agent, url := drainFixture(t, chattyProvider{1500})
	speak(t, url, 1)
	time.Sleep(200 * time.Millisecond) // the sockets are full
	started := time.Now()
	result := <-beginDrain(agent, 50*time.Millisecond, 10*time.Millisecond)
	waitForNobody(t, agent, 3*time.Second)
	if took := time.Since(started); took > 2500*time.Millisecond {
		t.Fatalf("took %v, %+v", took, result)
	}
}

func waitForNobody(t *testing.T, agent *Server, within time.Duration) {
	t.Helper()
	for deadline := time.Now().Add(within); ; time.Sleep(5 * time.Millisecond) {
		agent.drain.mu.Lock()
		active := agent.drain.active
		agent.drain.mu.Unlock()
		if active == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the connection is still counted")
		}
	}
}
