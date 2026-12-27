package server

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"translator-agent/internal/ast"
)

func TestTurnTiming(t *testing.T) {
	type step struct {
		at    int
		kind  string
		reply string
	}
	for _, tt := range []struct {
		name  string
		steps []step
		want  []string
	}{
		{"one sentence, button released", []step{
			{0, "source_partial", ""}, {100, "source_partial", ""}, {900, "finish", ""}, {1000, "source_final", ""},
			{1200, "translation_partial", "a"}, {1500, "tts_audio", "a"}, {1600, "tts_audio", "a"}, {1800, "translation_final", "a"},
		}, []string{"[heard_to_text_ms 1200 heard_to_voice_ms 1500 source_done_to_text_done_ms 800 finish_to_text_done_ms 900 finish_to_voice_ms 600]"}},
		{"two sentences that overlap", []step{
			{0, "source_partial", ""}, {1000, "source_final", ""}, {1100, "translation_partial", "a"},
			{1200, "source_partial", ""}, {1300, "tts_audio", "a"}, {1400, "translation_final", "a"},
			{2000, "source_final", ""}, {2100, "translation_partial", "b"}, {2150, "tts_audio", "a"}, {2500, "translation_final", "b"}, {2600, "tts_audio", "b"},
		}, []string{
			"[heard_to_text_ms 1100 heard_to_voice_ms 1300 source_done_to_text_done_ms 400]",
			"[heard_to_text_ms 900 heard_to_voice_ms 1400 source_done_to_text_done_ms 500]",
		}},
		{"a provider without ids", []step{
			{0, "source_final", ""}, {100, "translation_partial", ""}, {200, "tts_audio", ""}, {300, "translation_final", ""}, {350, "tts_audio", ""},
			{1000, "source_final", ""}, {1400, "translation_final", ""}, {1500, "tts_audio", ""},
		}, []string{
			"[heard_to_text_ms 100 heard_to_voice_ms 200 source_done_to_text_done_ms 300]",
			"[heard_to_text_ms 400 heard_to_voice_ms 500 source_done_to_text_done_ms 400]",
		}},
		{"translated while they still talk", []step{
			{0, "source_partial", ""}, {500, "translation_partial", "a"}, {900, "source_partial", ""}, {1000, "source_final", ""}, {1200, "translation_final", "a"}, {1300, "tts_audio", "a"},
			{5000, "source_partial", ""}, {5500, "translation_partial", "b"}, {6000, "source_final", ""}, {6200, "translation_final", "b"}, {6300, "tts_audio", "b"},
		}, []string{
			"[heard_to_text_ms 500 heard_to_voice_ms 1300 source_done_to_text_done_ms 200]",
			"[heard_to_text_ms 500 heard_to_voice_ms 1300 source_done_to_text_done_ms 200]",
		}},
		{"no voice", []step{{0, "source_final", ""}, {250, "translation_final", "a"}},
			[]string{"[heard_to_text_ms 250 source_done_to_text_done_ms 250]"}},
		{"nothing said", []step{{0, "finish", ""}, {10, "finished", ""}}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			timing := newTurnTiming(func(attrs ...any) { got = append(got, fmt.Sprint(attrs)) })
			begin := time.Now()
			for _, step := range tt.steps {
				now := begin.Add(time.Duration(step.at) * time.Millisecond)
				if step.kind == "finish" {
					timing.finished(now)
				} else {
					timing.observe(ast.Event{Type: step.kind, ReplyID: step.reply, Message: "secret"}, now)
				}
			}
			timing.end()
			timing.end()
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got  %v\nwant %v", got, tt.want)
			}
		})
	}
}

func TestTurnTimingForgetsOldSentences(t *testing.T) {
	timing := newTurnTiming(func(...any) {})
	for i := range 10 * maxTimedReplies {
		timing.observe(ast.Event{Type: "source_final"}, time.Now())
		timing.observe(ast.Event{Type: "source_final"}, time.Now())
		timing.observe(ast.Event{Type: "translation_partial", ReplyID: fmt.Sprint(i)}, time.Now())
	}
	if len(timing.replies) > maxTimedReplies || len(timing.order) > maxTimedReplies || len(timing.sources) > maxTimedReplies {
		t.Fatalf("kept %d replies, %d sources", len(timing.replies), len(timing.sources))
	}
}
