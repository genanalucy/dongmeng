// Package speechlang is the single definition of which languages the
// speech-to-speech pipeline accepts. The Agent start whitelist and the Cloud
// API's public GET /api/v1/languages both read the same environment variable
// through this same parser, so the two can never disagree at runtime.
//
// The Agent and the Cloud API are separate Go modules (and the Cloud API
// container mounts only ./cloud-api), so this file exists as two byte-identical
// copies: agent/internal/speechlang/speechlang.go and
// cloud-api/internal/speechlang/speechlang.go. TestCopiesAreIdentical in each
// module fails if the copies drift.
package speechlang

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
)

// EnvVar names the deployment setting shared by the Agent and the Cloud API.
// Unset or blank means Default. Both services must receive the same value.
const EnvVar = "LIVETRANS_SPEECH_LANGUAGES"

// defaultCodes is the product default. Do not expand it without a product
// decision; operators widen the list through EnvVar instead.
var defaultCodes = []string{"zh", "en", "fr", "vi"}

// speechCapable is the upper bound: languages the upstream realtime model
// documents with audio + text output. Text-only languages (for example el,
// uk) and unsupported ones (km, lo, my) are rejected so a misconfiguration
// can never advertise a language that cannot speak.
var speechCapable = map[string]struct{}{
	"zh": {}, "en": {}, "fr": {}, "vi": {}, "ar": {}, "pl": {}, "de": {}, "ru": {},
	"fil": {}, "ko": {}, "nl": {}, "cs": {}, "ms": {}, "pt": {}, "ja": {}, "sv": {},
	"th": {}, "tr": {}, "es": {}, "it": {}, "hi": {}, "id": {},
}

// List is an ordered, validated, duplicate-free set of language codes.
type List struct {
	codes []string
	set   map[string]struct{}
}

// Default returns the built-in zh, en, fr, vi list.
func Default() List {
	list, err := Parse("")
	if err != nil {
		panic(err) // unreachable: the default is valid by construction
	}
	return list
}

// FromEnv parses EnvVar using getenv (os.Getenv when nil).
func FromEnv(getenv func(string) string) (List, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	return Parse(getenv(EnvVar))
}

// Parse reads a comma-separated list. Blank input yields the default. Each
// entry is trimmed and must already be a lowercase code in speechCapable;
// duplicates and empty entries are rejected so a typo fails startup closed
// instead of silently shrinking or widening the list.
func Parse(raw string) (List, error) {
	raw = strings.TrimSpace(raw)
	var parts []string
	if raw == "" {
		parts = append(parts, defaultCodes...)
	} else {
		parts = strings.Split(raw, ",")
	}
	list := List{codes: make([]string, 0, len(parts)), set: make(map[string]struct{}, len(parts))}
	for _, part := range parts {
		code := strings.TrimSpace(part)
		if code == "" {
			return List{}, fmt.Errorf("%s contains an empty entry", EnvVar)
		}
		if _, ok := speechCapable[code]; !ok {
			return List{}, fmt.Errorf("%s contains unsupported language %q", EnvVar, code)
		}
		if _, dup := list.set[code]; dup {
			return List{}, fmt.Errorf("%s contains duplicate language %q", EnvVar, code)
		}
		list.set[code] = struct{}{}
		list.codes = append(list.codes, code)
	}
	if len(list.codes) < 2 {
		return List{}, fmt.Errorf("%s must list at least two languages", EnvVar)
	}
	return list, nil
}

// Codes returns a copy of the codes in configured order.
func (l List) Codes() []string {
	return append([]string(nil), l.codes...)
}

// Contains reports whether code is enabled.
func (l List) Contains(code string) bool {
	_, ok := l.set[code]
	return ok
}

// IsZero reports whether l was never parsed.
func (l List) IsZero() bool {
	return l.set == nil
}

// Version is a short deterministic fingerprint of the ordered list, so clients
// can tell whether their cached copy is current.
func (l List) Version() string {
	sum := sha256.Sum256([]byte(strings.Join(l.codes, ",")))
	return hex.EncodeToString(sum[:])[:12]
}
