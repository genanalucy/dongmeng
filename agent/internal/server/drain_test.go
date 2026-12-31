package server

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"translator-agent/internal/ast"
)

// slowProvider answers everything it heard after Finish, a moment later.
type slowProvider struct {
	mu       sync.Mutex
	sessions []*slowSession
	never    bool
}

type slowSession struct {
	fakeSession
	provider *slowProvider
	sink     ast.EventSink
	once     sync.Once
}

func (p *slowProvider) Start(_ context.Context, _ ast.StartRequest, sink ast.EventSink) (ast.Session, error) {
	session := &slowSession{provider: p, sink: sink}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sessions = append(p.sessions, session)
	return session, nil
}

func (s *slowSession) Finish(ctx context.Context) error {
	s.once.Do(func() {
		_ = s.fakeSession.Finish(ctx)
		if s.provider.never {
			return
		}
		time.AfterFunc(50*time.Millisecond, func() {
			s.sink.Emit(ast.Event{Type: "translation_final", Message: "last words", ReplyID: "a"})
			s.sink.Emit(ast.Event{Type: "tts_audio", Binary: []byte{1, 2}, ReplyID: "a"})
			s.sink.Emit(ast.Event{Type: "finished"})
		})
	})
	return nil
}

type drained struct {
	running int
	clean   bool
	took    time.Duration
}

func beginDrain(s *Server, limit, grace time.Duration) <-chan drained {
	result := make(chan drained, 1)
	started := time.Now()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		running, clean := s.Drain(ctx, grace)
		result <- drained{running, clean, time.Since(started)}
	}()
	for !closed(s.drain.draining) {
		time.Sleep(time.Millisecond)
	}
	return result
}

// rest reads until the socket closes: event types, codes and "audio".
func rest(t *testing.T, conn *websocket.Conn) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var got []string
	for {
		kind, payload, err := conn.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				t.Fatal("the socket stayed open")
			}
			return strings.Join(got, " ")
		}
		switch text := string(payload); {
		case kind == websocket.MessageBinary:
			got = append(got, "audio")
		case strings.Contains(text, `"error"`):
			if !strings.Contains(text, restartingCode) || !strings.Contains(text, restartingMessage) {
				t.Fatalf("event = %s", text)
			}
			got = append(got, "restarting")
		case strings.Contains(text, `"finished"`):
			got = append(got, "finished")
		case strings.Contains(text, "last words"):
			got = append(got, "text")
		}
	}
}

func drainFixture(t *testing.T, provider ast.Client) (*Server, string) {
	t.Helper()
	agent := New(Options{ASTClient: provider})
	ts := httptest.NewServer(agent.Handler())
	t.Cleanup(ts.Close)
	return agent, ts.URL
}

func speak(t *testing.T, url string, frames int) *websocket.Conn {
	t.Helper()
	conn := dial(t, url, "http://localhost:5173")
	t.Cleanup(func() { _ = conn.CloseNow() })
	start(t, conn, nil)
	if event := readEvent(t, conn); event.Type != "ready" {
		t.Fatalf("event = %#v", event)
	}
	for range frames {
		if err := conn.Write(context.Background(), websocket.MessageBinary, make([]byte, PCMFrameBytes)); err != nil {
			t.Fatal(err)
		}
	}
	return conn
}

func finishSpeaking(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	if err := wsjson.Write(context.Background(), conn, map[string]string{"type": "finish"}); err != nil {
		t.Fatal(err)
	}
}

func TestDrainWithNothingRunningIsImmediate(t *testing.T) {
	agent, url := drainFixture(t, &slowProvider{})
	if got := <-beginDrain(agent, 5*time.Second, 5*time.Second); !got.clean || got.running != 0 || got.took > time.Second {
		t.Fatalf("drain = %+v", got)
	}
	request, _ := http.NewRequest(http.MethodGet, url+"/ws/translate", nil)
	request.Header.Set("Origin", "http://localhost:5173")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Retry-After") == "" {
		t.Fatalf("a new translation got %d", response.StatusCode)
	}
}

func TestDrainLetsAShortTurnEndByItself(t *testing.T) {
	agent, url := drainFixture(t, &slowProvider{})
	conn := speak(t, url, 3)
	result := beginDrain(agent, 5*time.Second, 5*time.Second)
	finishSpeaking(t, conn)
	if got := rest(t, conn); got != "text audio finished" {
		t.Fatalf("the client got %q", got)
	}
	if got := <-result; !got.clean || got.running != 1 || got.took > 2*time.Second {
		t.Fatalf("drain = %+v", got)
	}
}

// Hanging up at once during a restart must not overtake the last event.
func TestDrainNeverHangsUpBeforeTheLastEvent(t *testing.T) {
	for range 4 {
		agent, url := drainFixture(t, &slowProvider{})
		conns := make([]*websocket.Conn, 60)
		for i := range conns {
			conns[i] = speak(t, url, 1)
		}
		result := beginDrain(agent, 10*time.Second, 10*time.Second)
		for _, conn := range conns {
			finishSpeaking(t, conn)
		}
		for _, conn := range conns {
			if got := rest(t, conn); got != "text audio finished" {
				t.Fatalf("the client got %q", got)
			}
		}
		if got := <-result; !got.clean {
			t.Fatalf("drain = %+v", got)
		}
	}
}

func TestDrainFinishesTheSentenceOfALongTranslation(t *testing.T) {
	provider := &slowProvider{}
	agent, url := drainFixture(t, provider)
	conn := speak(t, url, 7)
	result := beginDrain(agent, 5*time.Second, 50*time.Millisecond)
	// The speaker does not stop talking.
	talking := make(chan struct{})
	go func() {
		defer close(talking)
		for conn.Write(context.Background(), websocket.MessageBinary, make([]byte, PCMFrameBytes)) == nil {
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if got := rest(t, conn); got != "text audio restarting" {
		t.Fatalf("the client got %q", got)
	}
	<-talking
	if got := <-result; !got.clean || got.running != 1 || got.took > 2*time.Second {
		t.Fatalf("drain = %+v", got)
	}
	session := provider.sessions[0]
	session.mu.Lock()
	defer session.mu.Unlock()
	if len(session.audio) < 7 || session.finishCalls != 1 || !session.closed {
		t.Fatalf("frames %d, finishes %d, closed %v", len(session.audio), session.finishCalls, session.closed)
	}
}

func TestDrainCutsOffAStuckProviderAtTheLimit(t *testing.T) {
	agent, url := drainFixture(t, &slowProvider{never: true})
	conn := speak(t, url, 1)
	result := beginDrain(agent, 200*time.Millisecond, 50*time.Millisecond)
	if got := rest(t, conn); got != "restarting" {
		t.Fatalf("the client got %q", got)
	}
	if got := <-result; got.clean || got.took > 2*time.Second {
		t.Fatalf("drain = %+v", got)
	}
}

func TestDrainWaitsForTheUsageReport(t *testing.T) {
	agent := New(Options{ASTClient: &slowProvider{}})
	if !agent.drain.admit() {
		t.Fatal("not admitted")
	}
	agent.drain.hold()
	agent.drain.release()
	result := beginDrain(agent, 5*time.Second, 5*time.Second)
	select {
	case <-result:
		t.Fatal("did not wait")
	case <-time.After(30 * time.Millisecond):
	}
	agent.drain.release()
	if got := <-result; !got.clean {
		t.Fatalf("drain = %+v", got)
	}
}

func TestTimingIsLoggedWithoutTheWords(t *testing.T) {
	var log syncBuffer
	agent := New(Options{ASTClient: &slowProvider{}, Logger: slog.New(slog.NewTextHandler(&log, nil))})
	ts := httptest.NewServer(agent.Handler())
	defer ts.Close()
	conn := speak(t, ts.URL, 1)
	finishSpeaking(t, conn)
	for range 4 {
		if kind, payload, err := conn.Read(context.Background()); err != nil {
			t.Fatal(err)
		} else if kind == websocket.MessageText && strings.Contains(string(payload), "finished") {
			break
		}
	}
	text := log.String()
	for _, want := range []string{"event=translation_timing", "start_to_ready_ms=", "finish_to_text_done_ms=", "finish_to_voice_ms="} {
		if !strings.Contains(text, want) {
			t.Errorf("%s is missing in %s", want, text)
		}
	}
	if strings.Contains(text, "last words") {
		t.Fatal("the log contains what was said")
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
