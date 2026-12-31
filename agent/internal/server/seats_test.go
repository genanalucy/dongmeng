package server

import (
	"context"
	"fmt"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"translator-agent/internal/ast"
)

func TestSeatsRefuseOnlyNewcomers(t *testing.T) {
	now := time.Unix(1000, 0)
	s := newSeats(2)
	expect := func(step, device string, at time.Time, want bool) {
		t.Helper()
		if _, ok := s.take(device, at); ok != want {
			t.Fatalf("%s: take(%s) = %v, want %v", step, device, ok, want)
		}
	}
	expect("first", "a", now, true)
	expect("second", "b", now, true)
	expect("full", "c", now, false)
	expect("another turn of a", "a", now, true)
	s.leave("a", now, true)
	expect("a still translates", "c", now.Add(time.Hour), false)
	s.leave("a", now, true)
	expect("a just left", "c", now.Add(seatHold-time.Second), false)
	expect("a comes back", "a", now.Add(seatHold-time.Second), true)
	s.leave("a", now, true)
	expect("a is gone", "c", now.Add(seatHold), true)
	expect("full again", "a", now.Add(seatHold), false)
	// Refused by the Cloud or the provider: nothing to hold.
	s.leave("c", now, false)
	expect("c never translated", "a", now.Add(seatHold), true)
}

func TestSeatsWithoutALimit(t *testing.T) {
	s := newSeats(0)
	for i := range 1000 {
		if count, ok := s.take(fmt.Sprint(i), time.Now()); !ok || count != i+1 {
			t.Fatalf("take %d = %d, %v", i, count, ok)
		}
	}
}

func TestSeatsUnderLoad(t *testing.T) {
	s := newSeats(20)
	var active, peak, refused atomic.Int64
	var wg sync.WaitGroup
	for i := range 400 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			device := fmt.Sprint(i)
			if _, ok := s.take(device, time.Now()); !ok {
				refused.Add(1)
				return
			}
			for now := active.Add(1); ; {
				old := peak.Load()
				if now <= old || peak.CompareAndSwap(old, now) {
					break
				}
			}
			time.Sleep(time.Millisecond)
			active.Add(-1)
			s.leave(device, time.Now(), false)
		}()
	}
	wg.Wait()
	if peak.Load() > 20 || refused.Load() == 0 || len(s.taken) != 0 {
		t.Fatalf("peak %d, refused %d, left %d", peak.Load(), refused.Load(), len(s.taken))
	}
}

func TestAFullServerTellsNewcomersOnly(t *testing.T) {
	provider := &slowProvider{}
	ts := httptest.NewServer(New(Options{ASTClient: provider, MaxActive: 1}).Handler())
	defer ts.Close()
	begin := func(session string) *websocket.Conn {
		conn := dial(t, ts.URL, "http://localhost:5173")
		t.Cleanup(func() { _ = conn.CloseNow() })
		start(t, conn, map[string]any{"sessionId": session})
		return conn
	}
	const other = "33333333-3333-4333-8333-333333333333"
	first := begin(testSessionID)
	if event := readEvent(t, first); event.Type != "ready" {
		t.Fatalf("event = %#v", event)
	}
	if event := readEvent(t, begin(other)); event.Type != "error" || event.Code != "SERVER_BUSY" || event.Message != serverBusyMessage {
		t.Fatalf("event = %#v", event)
	}
	// Hanging up and coming back is not a newcomer.
	_ = first.Close(websocket.StatusNormalClosure, "")
	if event := readEvent(t, begin(testSessionID)); event.Type != "ready" {
		t.Fatalf("event = %#v", event)
	}
	if event := readEvent(t, begin(other)); event.Code != "SERVER_BUSY" {
		t.Fatalf("event = %#v", event)
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if len(provider.sessions) != 2 {
		t.Fatalf("the provider was started %d times", len(provider.sessions))
	}
}

type rateLimitedProvider struct{}

func (rateLimitedProvider) Start(context.Context, ast.StartRequest, ast.EventSink) (ast.Session, error) {
	return nil, ast.QwenError{Code: ast.QwenRateLimited}
}

func TestAProviderLimitReadsLikeAFullServer(t *testing.T) {
	ts := httptest.NewServer(New(Options{ASTClient: rateLimitedProvider{}, MaxActive: 1}).Handler())
	defer ts.Close()
	// Nobody translated, so the only seat is free again at once.
	for _, session := range []string{testSessionID, "33333333-3333-4333-8333-333333333333"} {
		conn := dial(t, ts.URL, "http://localhost:5173")
		start(t, conn, map[string]any{"sessionId": session})
		if event := readEvent(t, conn); event.Code != ast.QwenRateLimited || event.Message != serverBusyMessage {
			t.Fatalf("event = %#v", event)
		}
		// The server hangs up after it has left the seat.
		expectConnectionClosed(t, conn)
	}
}
