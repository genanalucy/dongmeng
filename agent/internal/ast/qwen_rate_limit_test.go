package ast

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestQwenRateLimitHasItsOwnCode(t *testing.T) {
	refuse := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "private detail", status) }
	}
	answer := func(code string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer conn.CloseNow()
			var update map[string]any
			_ = wsjson.Read(r.Context(), conn, &update)
			_ = wsjson.Write(r.Context(), conn, map[string]string{"code": code, "message": "private detail"})
			_, _, _ = conn.Read(r.Context())
		}
	}
	for name, test := range map[string]struct {
		handler http.HandlerFunc
		want    string
	}{
		"too many connections": {refuse(http.StatusTooManyRequests), QwenRateLimited},
		"wrong key":            {refuse(http.StatusUnauthorized), "QWEN_CONNECT_FAILED"},
		"throttled later":      {answer("Throttling.RateQuota"), QwenRateLimited},
		"not purchased":        {answer("AccessDenied.Unpurchased"), "QWEN_SESSION_REJECTED"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			server := httptest.NewTLSServer(test.handler)
			defer server.Close()
			client := qwenClient{apiKey: "test", host: strings.TrimPrefix(server.URL, "https://"), httpClient: server.Client()}
			if _, err := client.Start(ctx, StartRequest{TargetLanguage: "en"}, discardSink{}); err == nil || err.Error() != test.want {
				t.Fatalf("error = %v, want %s", err, test.want)
			}
		})
	}
}
