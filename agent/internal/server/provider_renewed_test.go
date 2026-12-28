package server

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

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
	var log bytes.Buffer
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
