package ast

import (
	"context"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Every connection to the provider costs money while it is open. Whatever way
// a session ends, also after it changed its connection, none may stay behind.
func TestEndedQwenSessionsLeaveNothingBehind(t *testing.T) {
	short := qwenNoSpeechAfter
	qwenNoSpeechAfter = 0
	defer func() { qwenNoSpeechAfter = short }()
	speak := func(t *testing.T, ctx context.Context, session Session, frames int) {
		for n := range frames {
			if err := session.SendAudio(ctx, frame(n)); err != nil {
				return // the provider is gone, which is what some cases want
			}
			time.Sleep(time.Millisecond)
		}
	}
	finish := func(t *testing.T, ctx context.Context, session Session, events chan Event) {
		if err := session.Finish(ctx); err != nil {
			t.Fatal(err)
		}
		for {
			select {
			case e := <-events:
				if e.Type == "finished" {
					return
				}
			case <-ctx.Done():
				t.Fatal("not finished")
			}
		}
	}
	for name, ending := range map[string]struct {
		provider *noisyProvider
		end      func(*testing.T, context.Context, Session, chan Event)
		dials    int32
	}{
		"finished": {dials: 1, provider: &noisyProvider{}, end: func(t *testing.T, ctx context.Context, session Session, events chan Event) {
			speak(t, ctx, session, 5)
			finish(t, ctx, session, events)
		}},
		"closed in the middle": {dials: 1, provider: &noisyProvider{}, end: func(t *testing.T, ctx context.Context, session Session, _ chan Event) {
			speak(t, ctx, session, 5)
		}},
		"finished on another connection": {dials: 3, provider: &noisyProvider{quits: 2, frames: 30}, end: func(t *testing.T, ctx context.Context, session Session, events chan Event) {
			speak(t, ctx, session, 150)
			finish(t, ctx, session, events)
		}},
		"the provider is gone for good": {dials: 2, provider: &noisyProvider{quits: 1, frames: 10, refuse: true}, end: func(t *testing.T, ctx context.Context, session Session, events chan Event) {
			speak(t, ctx, session, 60)
			for {
				select {
				case e := <-events:
					if e.Type == "error" {
						return
					}
				case <-ctx.Done():
					t.Fatal("no error")
				}
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			provider := ending.provider
			provider.replay = make(chan []byte, 512)
			server := httptest.NewTLSServer(provider)
			defer server.Close()
			events := make(chan Event, 64)
			client := qwenClient{apiKey: "test", host: strings.TrimPrefix(server.URL, "https://"), httpClient: server.Client()}
			session, err := client.Start(ctx, StartRequest{TargetLanguage: "en"}, qwenTestSink{events})
			if err != nil {
				t.Fatal(err)
			}
			ending.end(t, ctx, session, events)
			_ = session.Close()
			if dials := provider.dials.Load(); dials < ending.dials {
				t.Fatalf("%d provider connections, want at least %d", dials, ending.dials)
			}
			expectNoQwenLeft(t)
		})
	}
}

// The phone may hang up exactly while a new provider connection is opened.
func TestAQwenSessionClosedWhileItRenewsLeavesNothingBehind(t *testing.T) {
	short := qwenNoSpeechAfter
	qwenNoSpeechAfter = 0
	defer func() { qwenNoSpeechAfter = short }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	const sessions = 40
	var renewing atomic.Int32
	var all sync.WaitGroup
	for n := range sessions {
		provider := &noisyProvider{quits: 1, frames: 10, replay: make(chan []byte, 512)}
		server := httptest.NewTLSServer(provider)
		defer server.Close()
		client := qwenClient{apiKey: "test", host: strings.TrimPrefix(server.URL, "https://"), httpClient: server.Client()}
		session, err := client.Start(ctx, StartRequest{TargetLanguage: "en"}, qwenTestSink{make(chan Event, 64)})
		if err != nil {
			t.Fatal(err)
		}
		all.Add(2)
		quit := make(chan struct{})
		go func() {
			defer all.Done()
			for i := 0; session.SendAudio(ctx, frame(i)) == nil; i++ {
				if i == 10 {
					close(quit)
				}
				time.Sleep(time.Millisecond)
			}
			if provider.dials.Load() == 2 {
				renewing.Add(1)
			}
		}()
		go func() {
			defer all.Done()
			<-quit
			time.Sleep(time.Duration(n) * 250 * time.Microsecond)
			_ = session.Close()
		}()
	}
	all.Wait()
	if renewing.Load() == 0 {
		t.Fatal("no session got as far as a second connection")
	}
	expectNoQwenLeft(t)
}

// expectNoQwenLeft waits until no connection to the provider is open. Both ends
// run in the test, so one that is left also shows as a provider still serving.
func expectNoQwenLeft(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		buffer := make([]byte, 4<<20)
		left := ""
		for _, stack := range strings.Split(string(buffer[:runtime.Stack(buffer, true)]), "\n\n") {
			if strings.Contains(stack, "ast.(*qwen") || strings.Contains(stack, "ast.(*noisyProvider)") {
				left += stack + "\n\n"
			}
		}
		if left == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("left behind:\n%s", left)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
