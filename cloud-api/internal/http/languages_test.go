package httpapi

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/config"
	"github.com/dngmeng/cloud-api/internal/speechlang"
)

type languagesBody struct {
	Version   string `json:"version"`
	Languages []struct {
		Code string `json:"code"`
	} `json:"languages"`
}

func decodeLanguages(t *testing.T, raw []byte) (string, []string) {
	t.Helper()
	var body languagesBody
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	codes := make([]string, 0, len(body.Languages))
	for _, entry := range body.Languages {
		codes = append(codes, entry.Code)
	}
	return body.Version, codes
}

func TestPublicLanguagesDefaultsToFourWithoutAuth(t *testing.T) {
	router := testRouter(readinessFunc(nil), nil)
	response := request(router, http.MethodGet, "/api/v1/languages", "")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d %s", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	version, codes := decodeLanguages(t, response.Body.Bytes())
	if !reflect.DeepEqual(codes, []string{"zh", "en", "fr", "vi"}) {
		t.Fatalf("codes = %v", codes)
	}
	if version == "" || version != speechlang.Default().Version() {
		t.Fatalf("version = %q", version)
	}
	// Exact wire shape: only version and languages[{code}].
	var generic map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &generic); err != nil {
		t.Fatal(err)
	}
	if len(generic) != 2 {
		t.Fatalf("unexpected top-level keys: %v", generic)
	}
	for _, entry := range generic["languages"].([]any) {
		if fields := entry.(map[string]any); len(fields) != 1 {
			t.Fatalf("unexpected language fields: %v", fields)
		}
	}
}

func TestPublicLanguagesUsesConfiguredSharedList(t *testing.T) {
	list, err := speechlang.Parse("en,zh,ja")
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(RouterOptions{Config: config.Config{
		Environment: "test", DatabaseTimeout: time.Second, RateLimitRPS: 1000, RateLimitBurst: 1000,
		SpeechLanguages: list,
	}})
	response := request(router, http.MethodGet, "/api/v1/languages", "")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d %s", response.Code, response.Body.String())
	}
	version, codes := decodeLanguages(t, response.Body.Bytes())
	if !reflect.DeepEqual(codes, []string{"en", "zh", "ja"}) || version != list.Version() || version == speechlang.Default().Version() {
		t.Fatalf("version = %q codes = %v", version, codes)
	}
	if post := request(router, http.MethodPost, "/api/v1/languages", ""); post.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d", post.Code)
	}
}
