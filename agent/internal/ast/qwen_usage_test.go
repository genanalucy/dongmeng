package ast

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// The usage only goes to the log. Whatever it looks like, the translation goes on.
func TestAnUnusualUsageDoesNotEndTheTranslation(t *testing.T) {
	for _, usage := range []string{
		`null`, `7`, `{"input_tokens_details":null}`, `{"input_tokens_details":{"audio_tokens":27.5}}`,
		`{"input_tokens_details":[{"audio_tokens":27}]}`, `{"output_tokens_details":{"audio_tokens":"7"}}`,
	} {
		t.Run(usage, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
				if err != nil {
					return
				}
				defer conn.CloseNow()
				var update map[string]any
				_ = wsjson.Read(ctx, conn, &update)
				_ = wsjson.Write(ctx, conn, configuredSession())
				_ = wsjson.Write(ctx, conn, map[string]any{"type": "response.done", "response": map[string]any{"id": "r", "status": "completed", "usage": json.RawMessage(usage)}})
				_ = wsjson.Write(ctx, conn, map[string]string{"type": "session.finished"})
				_, _, _ = conn.Read(ctx)
			}))
			defer server.Close()
			sink := qwenTestSink{make(chan Event, 8)}
			client := qwenClient{apiKey: "test", host: strings.TrimPrefix(server.URL, "https://"), httpClient: server.Client()}
			session, err := client.Start(ctx, StartRequest{SourceLanguage: "zh", TargetLanguage: "en"}, sink)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			if event := <-sink.events; event.Type != "finished" {
				t.Errorf("the translation ended with %s %s", event.Type, event.Code)
			}
		})
	}
}
