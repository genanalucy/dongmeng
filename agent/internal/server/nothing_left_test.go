package server

import (
	"bytes"
	"context"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"translator-agent/internal/ast"
	"translator-agent/internal/cloudauth"
	"translator-agent/internal/sessionauth"
)

// goroutinesIn lists the goroutines that are running code of what.
func goroutinesIn(what string) []string {
	buffer := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buffer, true)
		if n < len(buffer) {
			buffer = buffer[:n]
			break
		}
		buffer = make([]byte, 2*len(buffer))
	}
	var found []string
	for _, stack := range strings.Split(string(buffer), "\n\n") {
		if strings.Contains(stack, what) {
			found = append(found, stack)
		}
	}
	return found
}

// endingClient is a provider that does one thing after it was started and one
// when it is told to finish.
type endingClient struct {
	started, finished func(ast.EventSink)
	open              *atomic.Int32 // provider connections, which cost money
}

type endingSession struct {
	fakeSession
	once   sync.Once
	client endingClient
	sink   ast.EventSink
}

func (c endingClient) Start(_ context.Context, _ ast.StartRequest, sink ast.EventSink) (ast.Session, error) {
	c.open.Add(1)
	if c.started != nil {
		go c.started(sink)
	}
	return &endingSession{client: c, sink: sink}, nil
}

func (s *endingSession) Finish(context.Context) error {
	if s.client.finished != nil {
		go s.client.finished(s.sink)
	}
	return nil
}

func (s *endingSession) Close() error {
	s.once.Do(func() { s.client.open.Add(-1) })
	return nil
}

// A server runs for weeks. Whatever way a connection ends, nothing of it may
// stay behind: no goroutine, no registry entry, no open connection on a seat,
// no provider connection.
func TestEndedConnectionsLeaveNothingBehind(t *testing.T) {
	const connections = 20
	hangUp := func(conn *websocket.Conn) { _ = conn.CloseNow() }
	readToEnd := func(conn *websocket.Conn) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for {
			kind, message, err := conn.Read(ctx)
			if err != nil || kind == websocket.MessageText && (bytes.Contains(message, []byte(`"finished"`)) || bytes.Contains(message, []byte(`"error"`))) {
				return // the app hangs up after the last event
			}
		}
	}
	speak := func(conn *websocket.Conn) {
		_ = conn.Write(context.Background(), websocket.MessageBinary, make([]byte, PCMFrameBytes))
	}
	for name, ending := range map[string]struct {
		client endingClient
		denied bool
		end    func(*websocket.Conn)
	}{
		"finished": {
			client: endingClient{finished: func(sink ast.EventSink) { sink.Emit(ast.Event{Type: "finished"}) }},
			end: func(conn *websocket.Conn) {
				speak(conn)
				_ = conn.Write(context.Background(), websocket.MessageText, []byte(`{"type":"finish"}`))
				readToEnd(conn)
			},
		},
		"the phone vanishes": {end: func(conn *websocket.Conn) { speak(conn); hangUp(conn) }},
		"the phone vanishes after finish": {end: func(conn *websocket.Conn) {
			_ = conn.Write(context.Background(), websocket.MessageText, []byte(`{"type":"finish"}`))
			hangUp(conn)
		}},
		"the phone sends nonsense": {end: func(conn *websocket.Conn) {
			_ = conn.Write(context.Background(), websocket.MessageText, []byte(`{`))
			readToEnd(conn)
		}},
		"the Cloud ends the session": {denied: true, end: readToEnd},
		"the provider fails":         {client: endingClient{started: func(sink ast.EventSink) { sink.Emit(ast.Event{Type: "error", Code: "X", Message: "x"}) }}, end: readToEnd},
		"the phone stops reading and goes": {client: endingClient{started: func(sink ast.EventSink) {
			for range 400 {
				sink.Emit(ast.Event{Type: "tts_audio", Binary: make([]byte, 32<<10), SegmentID: 1, TargetLanguage: "en"})
			}
		}}, end: func(conn *websocket.Conn) { time.Sleep(200 * time.Millisecond); hangUp(conn) }},
	} {
		t.Run(name, func(t *testing.T) {
			verifier, err := sessionauth.NewVerifier(sessionauth.Config{
				HMACKey: testSessionKey, Issuer: testIssuer, Audience: testAudience,
				ClockSkew: 30 * time.Second, MaxLifetime: 5 * time.Minute,
			})
			if err != nil {
				t.Fatal(err)
			}
			ending.client.open = new(atomic.Int32)
			authorizer := &scriptedAuthorizer{decision: cloudauth.Decision{Active: true}}
			s := New(Options{ASTClient: ending.client, SessionVerifier: verifier, CloudAuthorizer: authorizer, Governance: testGovernanceTimings})
			ts := httptest.NewServer(s.Handler())
			defer ts.Close()
			var all sync.WaitGroup
			for range connections {
				conn := dialGoverned(t, ts)
				startAuthorized(t, conn, nil)
				all.Add(1)
				go func() { defer all.Done(); defer conn.CloseNow(); ending.end(conn) }()
			}
			if ending.denied {
				authorizer.set(cloudauth.Decision{Reason: cloudauth.ReasonEnded}, nil)
			}
			all.Wait()
			deadline := time.Now().Add(10 * time.Second)
			for {
				left := goroutinesIn("internal/server.(*Server)")
				s.registry.mu.Lock()
				entries := len(s.registry.entries)
				s.registry.mu.Unlock()
				open := 0
				s.seats.mu.Lock()
				for _, taken := range s.seats.taken {
					open += taken.connections
				}
				s.seats.mu.Unlock()
				if len(left) == 0 && entries == 0 && open == 0 && ending.client.open.Load() == 0 {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("left behind: %d goroutines, %d registry entries, %d connections on seats, %d provider connections\n%s", len(left), entries, open, ending.client.open.Load(), strings.Join(left[:min(len(left), 2)], "\n\n"))
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}
