package ast

import (
	"context"
	"slices"
	"testing"
	"time"
)

// Somebody who turned the spoken translation off gets the same words, and the
// provider is not asked for speech that nobody hears.
func TestSubtitlesOnlyAsksForNoSpeech(t *testing.T) {
	for _, keeps := range []bool{false, true} {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		provider := &hearingProvider{}
		client := keepingClient(t, provider).(qwenClient)
		if !keeps {
			client.keeper = nil
		}
		sink := qwenTestSink{make(chan Event, 64)}
		session, err := client.Start(ctx, StartRequest{SessionID: "a", Mode: ModeSubtitles, TargetLanguage: "en"}, sink)
		if err != nil {
			t.Fatalf("keeps %v: %v", keeps, err)
		}
		for range 5 {
			if err := session.SendAudio(ctx, frame(1)); err != nil {
				t.Fatal(err)
			}
		}
		if err := session.Finish(ctx); err != nil {
			t.Fatal(err)
		}
		var seen []string
		for done := false; !done; {
			select {
			case e := <-sink.events:
				seen = append(seen, e.Type+" "+e.Message+e.SourceText+e.TranslatedText)
				done = e.Type == "finished" || e.Type == "error"
			case <-ctx.Done():
				t.Fatalf("keeps %v: never finished, got %q", keeps, seen)
			}
		}
		_ = session.Close()
		for _, want := range []string{"source_final source 1", "translation_partial en 1", "translation_final en 1", "turn_completed source 1en 1", "finished "} {
			if !slices.Contains(seen, want) {
				t.Errorf("keeps %v: no %q in %q", keeps, want, seen)
			}
		}
		if got := provider.textOnly.Load(); got != 1 {
			t.Errorf("keeps %v: %d connections without speech, want 1", keeps, got)
		}
	}
}

// Turning it on again must not get a connection that never speaks.
func TestSubtitlesAndSpeechDoNotShareAConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	provider := &hearingProvider{}
	client := keepingClient(t, provider)
	turn := func(mode string, sentence byte) {
		sink := qwenTestSink{make(chan Event, 64)}
		session, err := client.Start(ctx, StartRequest{SessionID: "a", Mode: mode, TargetLanguage: "en"}, sink)
		if err != nil {
			t.Fatal(err)
		}
		defer session.Close()
		for range 10 {
			if err := session.SendAudio(ctx, frame(int(sentence))); err != nil {
				t.Fatal(err)
			}
		}
		if err := session.Finish(ctx); err != nil {
			t.Fatal(err)
		}
		for {
			select {
			case e := <-sink.events:
				if e.Type == "error" {
					t.Fatalf("%s sentence %d: %s", mode, sentence, e.Code)
				}
				if e.Type == "finished" {
					return
				}
			case <-ctx.Done():
				t.Fatalf("%s sentence %d never finished", mode, sentence)
			}
		}
	}
	turn(ModeSubtitles, 1)
	turn(ModeSpeech, 2)
	turn(ModeSubtitles, 3)
	turn(ModeSpeech, 4)
	if dials, silent := provider.dials.Load(), provider.textOnly.Load(); dials != 2 || silent != 1 {
		t.Errorf("%d connections, %d without speech; want 2 and 1", dials, silent)
	}
}
