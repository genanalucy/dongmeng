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

// qwenPlay answers one connection with script once the setup is done.
func qwenPlay(t *testing.T, script func(ctx context.Context, conn *websocket.Conn)) (Session, qwenTestSink) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		var message map[string]any
		_ = wsjson.Read(ctx, conn, &message)
		_ = wsjson.Write(ctx, conn, configuredSession())
		script(ctx, conn)
	}))
	sink := qwenTestSink{make(chan Event, 1000)}
	client := qwenClient{apiKey: "test", host: strings.TrimPrefix(server.URL, "https://"), httpClient: server.Client()}
	session, err := client.Start(ctx, StartRequest{TargetLanguage: "vi"}, sink)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close(); cancel(); server.Close() })
	return session, sink
}

func partial(ctx context.Context, conn *websocket.Conn) error {
	return wsjson.Write(ctx, conn, map[string]any{"type": "response.audio_transcript.delta", "item_id": "a", "delta": "x"})
}

// ending waits for the event that ends a translation.
func ending(t *testing.T, sink qwenTestSink) Event {
	t.Helper()
	for late := time.After(4 * time.Second); ; {
		select {
		case e := <-sink.events:
			if e.Type == "finished" || e.Type == "error" {
				return e
			}
		case <-late:
			t.Fatal("the translation never ended")
		}
	}
}

func shortFinish(t *testing.T, quiet, limit time.Duration) {
	beforeQuiet, beforeLimit := qwenFinishQuiet, qwenFinishLimit
	qwenFinishQuiet, qwenFinishLimit = quiet, limit
	t.Cleanup(func() { qwenFinishQuiet, qwenFinishLimit = beforeQuiet, beforeLimit })
}

// After a network break the app sends up to 90 seconds at once. The end of it
// may take Qwen a while; as long as the translation goes on it is not cut off.
func TestQwenMayTakeLongToFinishWhileItTranslates(t *testing.T) {
	shortFinish(t, 200*time.Millisecond, 3*time.Second)
	session, sink := qwenPlay(t, func(ctx context.Context, conn *websocket.Conn) {
		var message map[string]any
		_ = wsjson.Read(ctx, conn, &message)
		for range 20 {
			_ = partial(ctx, conn)
			time.Sleep(40 * time.Millisecond)
		}
		_ = wsjson.Write(ctx, conn, map[string]any{"type": "session.finished"})
		<-ctx.Done()
	})
	if err := session.Finish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e := ending(t, sink); e.Type != "finished" {
		t.Fatalf("event = %+v", e)
	}
}

// Silence after the end is still a failure, and so is talking for ever.
func TestQwenFinishStillEnds(t *testing.T) {
	for name, talks := range map[string]bool{"silent": false, "endless": true} {
		t.Run(name, func(t *testing.T) {
			shortFinish(t, 200*time.Millisecond, 600*time.Millisecond)
			session, sink := qwenPlay(t, func(ctx context.Context, conn *websocket.Conn) {
				var message map[string]any
				_ = wsjson.Read(ctx, conn, &message)
				for talks && partial(ctx, conn) == nil {
					time.Sleep(20 * time.Millisecond)
				}
				<-ctx.Done()
			})
			started := time.Now()
			if err := session.Finish(context.Background()); err != nil {
				t.Fatal(err)
			}
			e := ending(t, sink)
			took := time.Since(started)
			if e.Code != "QWEN_FINISH_TIMEOUT" || talks && took < 500*time.Millisecond || !talks && took > 500*time.Millisecond {
				t.Fatalf("event = %+v after %v", e, took)
			}
		})
	}
}

// The answer to a ping waits behind everything Qwen already sent. While that
// arrives, the connection is not dead.
func TestQwenConnectionThatStillTalksIsNotDead(t *testing.T) {
	every, wait := qwenPingEvery, qwenPingWait
	qwenPingEvery, qwenPingWait = 30*time.Millisecond, 100*time.Millisecond
	defer func() { qwenPingEvery, qwenPingWait = every, wait }()
	session, sink := qwenPlay(t, func(ctx context.Context, conn *websocket.Conn) {
		// Pings are answered only while somebody reads.
		go func() { _, _, _ = conn.Read(ctx) }()
		for partial(ctx, conn) == nil {
			time.Sleep(10 * time.Millisecond)
		}
	})
	time.Sleep(100 * time.Millisecond)
	_ = session.SendAudio(context.Background(), make([]byte, 2))
	for late := time.After(800 * time.Millisecond); ; {
		select {
		case e := <-sink.events:
			if e.Type == "error" {
				t.Fatalf("event = %+v", e)
			}
		case <-late:
			return
		}
	}
}
