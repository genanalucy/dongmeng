package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestLoadSpeechLanguagesDefaultsToFour(t *testing.T) {
	setRequiredEnvironment(t)
	t.Setenv("LIVETRANS_SPEECH_LANGUAGES", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := cfg.SpeechLanguages.Codes(); !reflect.DeepEqual(got, []string{"zh", "en", "fr", "vi"}) {
		t.Fatalf("SpeechLanguages = %v", got)
	}
}

func TestLoadSpeechLanguagesOverrideAndFailClosed(t *testing.T) {
	setRequiredEnvironment(t)
	t.Setenv("LIVETRANS_SPEECH_LANGUAGES", "zh,en,ja")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := cfg.SpeechLanguages.Codes(); !reflect.DeepEqual(got, []string{"zh", "en", "ja"}) {
		t.Fatalf("SpeechLanguages = %v", got)
	}
	for _, bad := range []string{"zh,el", "zh,,en", "zh,EN"} {
		t.Setenv("LIVETRANS_SPEECH_LANGUAGES", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "LIVETRANS_SPEECH_LANGUAGES") {
			t.Fatalf("Load() with %q error = %v", bad, err)
		}
	}
}
