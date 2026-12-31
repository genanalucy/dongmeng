package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func enableRecordingsEnvironment(t *testing.T) {
	t.Helper()
	enableHistoryEnvironment(t, randomHistoryRootKey(t), "1")
	t.Setenv("RECORDINGS_ENABLED", "true")
	t.Setenv("RECORDINGS_DIR", t.TempDir())
	t.Setenv("RECORDINGS_MAX_BYTES", "")
	t.Setenv("RECORDINGS_USER_MAX_BYTES", "")
}

func TestRecordingsAreDisabledByDefault(t *testing.T) {
	setRequiredEnvironment(t)
	t.Setenv("RECORDINGS_ENABLED", "")
	// A leftover directory setting must neither enable nor break anything.
	t.Setenv("RECORDINGS_DIR", filepath.Join(t.TempDir(), "missing"))
	cfg, err := Load()
	if err != nil || cfg.RecordingsEnabled {
		t.Fatalf("Load() = enabled %v, %v", cfg.RecordingsEnabled, err)
	}
}

func TestLoadAcceptsEnabledRecordingsWithDefaultLimits(t *testing.T) {
	enableRecordingsEnvironment(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.RecordingsEnabled || cfg.RecordingsMaxBytes != 104857600 || cfg.RecordingsUserMaxBytes != 2147483648 {
		t.Fatalf("limits = %d/%d", cfg.RecordingsMaxBytes, cfg.RecordingsUserMaxBytes)
	}
}

func TestLoadFailsClosedWhenEnabledRecordingsAreMisconfigured(t *testing.T) {
	for name, test := range map[string]struct{ variable, value, problem string }{
		"no directory":            {"RECORDINGS_DIR", "", "RECORDINGS_DIR"},
		"relative directory":      {"RECORDINGS_DIR", "recordings", "RECORDINGS_DIR"},
		"missing directory":       {"RECORDINGS_DIR", filepath.Join(t.TempDir(), "missing"), "RECORDINGS_DIR"},
		"history disabled":        {"HISTORY_ENABLED", "false", "HISTORY_ENABLED"},
		"history key missing":     {"HISTORY_ROOT_KEY", "", "HISTORY_ROOT_KEY"},
		"zero recording limit":    {"RECORDINGS_MAX_BYTES", "0", "RECORDINGS_MAX_BYTES"},
		"non numeric limit":       {"RECORDINGS_MAX_BYTES", "100MB", "RECORDINGS_MAX_BYTES"},
		"user cap below one file": {"RECORDINGS_USER_MAX_BYTES", "1000", "RECORDINGS_USER_MAX_BYTES"},
		"malformed switch":        {"RECORDINGS_ENABLED", "maybe", "RECORDINGS_ENABLED"},
	} {
		t.Run(name, func(t *testing.T) {
			enableRecordingsEnvironment(t)
			t.Setenv(test.variable, test.value)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), test.problem) {
				t.Fatalf("Load() error = %v, want %s", err, test.problem)
			}
		})
	}
}
