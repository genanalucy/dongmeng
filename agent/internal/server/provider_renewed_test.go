package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"translator-agent/internal/ast"
)

type renewingProvider struct{}

func (renewingProvider) Start(_ context.Context, _ ast.StartRequest, sink ast.EventSink) (ast.Session, error) {
	sink.Emit(ast.Event{Type: "provider_renewed"})
	sink.Emit(ast.Event{Type: "source_final", Message: "你好"})
	sink.Emit(ast.Event{Type: "error", Code: "QWEN_UPSTREAM_ERROR", Message: "Qwen translation service error", UpstreamCode: "internal_error"})
	return &fakeSession{}, nil
}

// A new provider connection is the operator's business, and so is the
// provider's own error code. The client hears of neither.
func TestARenewedProviderConnectionStaysInTheLog(t *testing.T) {
	var log syncBuffer
	ts := httptest.NewServer(New(Options{ASTClient: renewingProvider{}, Logger: slog.New(slog.NewJSONHandler(&log, nil))}).Handler())
	conn := dial(t, ts.URL, "http://localhost:5173")
	start(t, conn, nil)
	for _, want := range []string{"ready", "source_final", "error"} {
		if event := readEvent(t, conn); event.Type != want {
			t.Fatalf("event = %#v, want %s", event, want)
		}
	}
	_ = conn.CloseNow()
	ts.Close()
	for _, want := range []string{`"ast_provider_renewed"`, `"upstream_code":"internal_error"`} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("%s is not in the log", want)
		}
	}
}

type meteredSession struct{ fakeSession }

func (*meteredSession) Usage() ast.Usage {
	return ast.Usage{Connections: 2, AudioInTokens: 540, AudioOutTokens: 7, TextOutTokens: 2}
}

type meteredProvider struct{}

func (meteredProvider) Start(context.Context, ast.StartRequest, ast.EventSink) (ast.Session, error) {
	return &meteredSession{}, nil
}

func TestWhatATranslationUsedIsInTheLog(t *testing.T) {
	var log syncBuffer
	ts := httptest.NewServer(New(Options{ASTClient: meteredProvider{}, Logger: slog.New(slog.NewTextHandler(&log, nil))}).Handler())
	conn := dial(t, ts.URL, "http://localhost:5173")
	start(t, conn, nil)
	if event := readEvent(t, conn); event.Type != "ready" {
		t.Fatalf("event = %#v", event)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
	ts.Close()
	want := "event=provider_usage audio_seconds=0 connections=2 audio_in_tokens=540 audio_out_tokens=7 text_out_tokens=2"
	for range 100 {
		if strings.Contains(log.String(), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("not in the log: %s", want)
}

// stuckSession takes audio only until the connection is given up, like one
// that waits for a new connection to the provider.
type stuckSession struct {
	fakeSession
	sending, stopped chan struct{}
}

func (s *stuckSession) SendAudio(ctx context.Context, _ []byte) error {
	close(s.sending)
	<-ctx.Done()
	close(s.stopped)
	return ctx.Err()
}

type sessionProvider struct {
	session ast.Session
	sink    ast.EventSink
}

func (p *sessionProvider) Start(_ context.Context, _ ast.StartRequest, sink ast.EventSink) (ast.Session, error) {
	p.sink = sink
	return p.session, nil
}

func TestNothingIsSentToTheProviderForAClientThatLeft(t *testing.T) {
	session := &stuckSession{sending: make(chan struct{}), stopped: make(chan struct{})}
	ts := httptest.NewServer(New(Options{ASTClient: &sessionProvider{session: session}}).Handler())
	conn := dial(t, ts.URL, "http://localhost:5173")
	start(t, conn, nil)
	readEvent(t, conn)
	if err := conn.Write(context.Background(), websocket.MessageBinary, make([]byte, PCMFrameBytes)); err != nil {
		t.Fatal(err)
	}
	<-session.sending
	_ = conn.CloseNow()
	select {
	case <-session.stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("the audio still waits for the provider")
	}
}

type failingFinish struct {
	fakeSession
	provider *sessionProvider
}

func (s *failingFinish) Finish(context.Context) error {
	s.provider.sink.Emit(ast.Event{Type: "error", Code: "QWEN_CONNECTION_CLOSED", Message: "translation connection closed before completion"})
	return errors.New("closed")
}

func TestAFailedFinishIsReportedOnce(t *testing.T) {
	provider := &sessionProvider{}
	provider.session = &failingFinish{provider: provider}
	ts := httptest.NewServer(New(Options{ASTClient: provider}).Handler())
	defer ts.Close()
	conn := dial(t, ts.URL, "http://localhost:5173")
	start(t, conn, nil)
	readEvent(t, conn)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"finish"}`)); err != nil {
		t.Fatal(err)
	}
	if event := readEvent(t, conn); event.Code != "QWEN_CONNECTION_CLOSED" {
		t.Fatalf("event = %#v", event)
	}
	if _, more, err := conn.Read(ctx); err == nil {
		t.Fatalf("a second event: %s", more)
	}
}
