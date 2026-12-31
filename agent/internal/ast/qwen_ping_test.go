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

// A provider connection that goes dead is noticed. One that never answered a
// ping is left alone: it may just not support them.
func TestQwenDeadConnectionIsNoticed(t *testing.T) {
	every, wait := qwenPingEvery, qwenPingWait
	qwenPingEvery, qwenPingWait = 30*time.Millisecond, 100*time.Millisecond
	defer func() { qwenPingEvery, qwenPingWait = every, wait }()
	for _, answers := range []bool{true, false} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer conn.CloseNow()
			var message map[string]any
			_ = wsjson.Read(ctx, conn, &message)
			_ = wsjson.Write(ctx, conn, configuredSession())
			if answers {
				// Pings are answered only while somebody reads.
				_ = wsjson.Read(ctx, conn, &message)
			}
			<-ctx.Done()
		}))
		sink := qwenTestSink{make(chan Event, 4)}
		client := qwenClient{apiKey: "test", host: strings.TrimPrefix(server.URL, "https://"), httpClient: server.Client()}
		s, err := client.Start(ctx, StartRequest{TargetLanguage: "vi"}, sink)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		_ = s.SendAudio(ctx, make([]byte, 2))
		select {
		case e := <-sink.events:
			if !answers || e.Code != "QWEN_CONNECTION_CLOSED" {
				t.Errorf("answers %v: event = %+v", answers, e)
			}
		case <-time.After(700 * time.Millisecond):
			if answers {
				t.Error("the dead connection was not noticed")
			}
		}
		_ = s.Close()
		cancel()
		server.Close()
	}
}
