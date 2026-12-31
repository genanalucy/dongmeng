package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"translator-agent/internal/speechlang"
)

func startPayload(t *testing.T, source, target string) []byte {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"type": "start", "sessionId": testSessionID, "mode": "s2s", "sourceLanguage": source, "targetLanguage": target,
		"targetAudioFormat": "pcm", "targetAudioRate": 16000,
	})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

// The default whitelist must stay exactly zh, en, fr, vi and keep rejecting
// every other code, including speech-capable ones not yet enabled.
func TestDefaultWhitelistStillRejectsOtherCodes(t *testing.T) {
	languages := speechlang.Default()
	for _, code := range []string{"de", "es", "ja", "ko", "sv", "el", "uk", "km", "lo", "my", "ZH", "zh-CN", "auto", ""} {
		if _, err := parseStart(startPayload(t, code, "en"), false, languages); err == nil {
			t.Fatalf("source %q must be rejected by the default whitelist", code)
		}
		if _, err := parseStart(startPayload(t, "zh", code), false, languages); err == nil {
			t.Fatalf("target %q must be rejected by the default whitelist", code)
		}
	}
	for _, pair := range [][2]string{{"zh", "en"}, {"en", "fr"}, {"fr", "vi"}, {"vi", "zh"}} {
		if _, err := parseStart(startPayload(t, pair[0], pair[1]), false, languages); err != nil {
			t.Fatalf("pair %v must be accepted: %v", pair, err)
		}
	}
}

// The list chosen on 2026-12-28 for the next deployment: every pair starts.
func TestEveryPairOfTheTwentyTwoStarts(t *testing.T) {
	languages, err := speechlang.Parse("zh,en,fr,vi,ja,ko,es,pt,de,it,ru,ar,hi,id,ms,th,fil,tr,nl,pl,cs,sv")
	if err != nil || len(languages.Codes()) != 22 {
		t.Fatalf("%d languages, %v", len(languages.Codes()), err)
	}
	for _, source := range languages.Codes() {
		for _, target := range languages.Codes() {
			start, err := parseStart(startPayload(t, source, target), false, languages)
			if source == target {
				if err == nil {
					t.Errorf("%s to itself was accepted", source)
				}
				continue
			}
			if err != nil || start.SourceLanguage != source || start.TargetLanguage != target {
				t.Errorf("%s to %s: %+v, %v", source, target, start.StartRequest, err)
			}
		}
	}
}

func TestServerZeroOptionsUseDefaultWhitelist(t *testing.T) {
	ts := testHTTPServer(&fakeClient{})
	defer ts.Close()
	conn := dial(t, ts.URL, "http://localhost:5173")
	defer conn.CloseNow()
	start(t, conn, map[string]any{"sourceLanguage": "ja"})
	if event := readEvent(t, conn); event.Type != "error" || event.Code != "INVALID_START" {
		t.Fatalf("event = %#v", event)
	}
}

func TestServerHonorsConfiguredWhitelist(t *testing.T) {
	languages, err := speechlang.Parse("zh,ja")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(New(Options{ASTClient: &fakeClient{}, SupportedLanguages: languages}).Handler())
	defer ts.Close()

	accepted := dial(t, ts.URL, "http://localhost:5173")
	start(t, accepted, map[string]any{"sourceLanguage": "zh", "targetLanguage": "ja"})
	if event := readEvent(t, accepted); event.Type != "ready" {
		t.Fatalf("configured pair rejected: %#v", event)
	}
	_ = accepted.CloseNow()

	// en is in the default list but not in this deployment's list.
	rejected := dial(t, ts.URL, "http://localhost:5173")
	defer rejected.CloseNow()
	start(t, rejected, map[string]any{"sourceLanguage": "zh", "targetLanguage": "en"})
	if event := readEvent(t, rejected); event.Type != "error" || event.Code != "INVALID_START" {
		t.Fatalf("unlisted language accepted: %#v", event)
	}
}
