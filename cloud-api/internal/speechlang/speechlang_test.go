package speechlang

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDefaultIsExactlyFourLanguages(t *testing.T) {
	list := Default()
	if got, want := list.Codes(), []string{"zh", "en", "fr", "vi"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Default() = %v, want %v", got, want)
	}
	for _, code := range []string{"de", "es", "ja", "el", "uk", "km", "lo", "my", "ZH", ""} {
		if list.Contains(code) {
			t.Fatalf("default list must not contain %q", code)
		}
	}
	if list.Version() != Default().Version() || len(list.Version()) != 12 {
		t.Fatalf("version must be deterministic 12-hex: %q", list.Version())
	}
}

func TestFromEnvUsesSharedVariable(t *testing.T) {
	list, err := FromEnv(func(name string) string {
		if name != "LIVETRANS_SPEECH_LANGUAGES" {
			t.Fatalf("unexpected env lookup %q", name)
		}
		return " zh , ja,de "
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := list.Codes(); !reflect.DeepEqual(got, []string{"zh", "ja", "de"}) {
		t.Fatalf("codes = %v", got)
	}
	if list.Version() == Default().Version() {
		t.Fatal("different lists must have different versions")
	}
	blank, err := FromEnv(func(string) string { return "   " })
	if err != nil || !reflect.DeepEqual(blank.Codes(), Default().Codes()) {
		t.Fatalf("blank env = %v, %v", blank.Codes(), err)
	}
}

func TestParseFailsClosed(t *testing.T) {
	for _, raw := range []string{
		"zh,,en", "zh,EN", "zh,el", "zh,uk", "zh,km", "zh,lo", "zh,my", "zh,xx", "zh,zh,en", "zh", "zh;en", "*",
	} {
		if list, err := Parse(raw); err == nil {
			t.Fatalf("Parse(%q) = %v, want error", raw, list.Codes())
		}
	}
}

func TestCodesReturnsCopy(t *testing.T) {
	list := Default()
	codes := list.Codes()
	codes[0] = "xx"
	if list.Codes()[0] != "zh" || list.Contains("xx") {
		t.Fatal("Codes() must not expose internal state")
	}
}

// TestCopiesAreIdentical guards the deliberate duplication between the Agent
// and Cloud API modules. It is skipped only when the sibling module is not
// present on disk (for example inside the cloud-api-only container mount).
func TestCopiesAreIdentical(t *testing.T) {
	mine, err := os.ReadFile("speechlang.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, sibling := range []string{
		filepath.Join("..", "..", "..", "agent", "internal", "speechlang", "speechlang.go"),
		filepath.Join("..", "..", "..", "cloud-api", "internal", "speechlang", "speechlang.go"),
	} {
		other, err := os.ReadFile(sibling)
		if os.IsNotExist(err) {
			t.Logf("sibling copy %s not present; skipping drift check", sibling)
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(mine, other) {
			t.Fatalf("%s differs from this module's speechlang.go; keep both copies byte-identical", sibling)
		}
	}
}
