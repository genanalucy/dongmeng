package server

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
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
	var log logBuffer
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

// logBuffer is read while the server still writes to it.
type logBuffer struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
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
	var log logBuffer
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
