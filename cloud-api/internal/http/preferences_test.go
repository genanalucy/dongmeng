package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/config"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

type preferencesTestStore struct {
	adminContractStore
	saved map[uuid.UUID]domain.TranslationPreferences
}

func (s *preferencesTestStore) TranslationPreferences(_ context.Context, user uuid.UUID) (domain.TranslationPreferences, error) {
	x, ok := s.saved[user]
	if !ok {
		return x, domain.ErrNotFound
	}
	return x, nil
}

func (s *preferencesTestStore) SaveTranslationPreferences(_ context.Context, user uuid.UUID, x domain.TranslationPreferences, base *time.Time) error {
	if base != nil && !s.saved[user].UpdatedAt.Equal(*base) {
		return domain.ErrConflict
	}
	s.saved[user] = x
	return nil
}

func preferencesRouter() (http.Handler, *preferencesTestStore) {
	store := &preferencesTestStore{adminContractStore: adminContractStore{enabled: true}, saved: map[uuid.UUID]domain.TranslationPreferences{}}
	return NewRouter(RouterOptions{Config: config.Config{Environment: "test", DatabaseTimeout: time.Second, RateLimitRPS: 1000, RateLimitBurst: 1000}, Store: store, Tokens: agentTestTokenIssuer(), Now: func() time.Time { return agentTestNow }}), store
}

const preferencesPath = "/api/v1/account/preferences"

func TestPreferencesAreSavedForTheCaller(t *testing.T) {
	router, store := preferencesRouter()
	user, other := uuid.New(), uuid.New()
	token := adminAccessToken(t, agentTestTokenIssuer(), user, domain.RoleUser, agentTestNow)
	otherToken := adminAccessToken(t, agentTestTokenIssuer(), other, domain.RoleUser, agentTestNow)
	if response := accountRequest(router, http.MethodGet, preferencesPath, token, ""); response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != `{"preferences":null}` {
		t.Fatalf("nothing saved = %d %s", response.Code, response.Body)
	}
	pairs := `"language_pairs":[{"source_language":"zh","target_language":"ja"},{"source_language":"zh","target_language":"en"}]`
	put := accountRequest(router, http.MethodPut, preferencesPath, token, `{"start_mode":"face_to_face",`+pairs+`}`)
	if put.Code != http.StatusOK || !strings.Contains(put.Body.String(), `"start_mode":"face_to_face",`+pairs) {
		t.Fatalf("saved = %d %s", put.Code, put.Body)
	}
	want := domain.TranslationPreferences{StartMode: domain.StartModeFaceToFace, LanguagePairs: []domain.LanguagePair{{SourceLanguage: "zh", TargetLanguage: "ja"}, {SourceLanguage: "zh", TargetLanguage: "en"}}, UpdatedAt: agentTestNow.UTC()}
	if !reflect.DeepEqual(store.saved[user], want) {
		t.Fatalf("stored %+v, want %+v", store.saved[user], want)
	}
	if get := accountRequest(router, http.MethodGet, preferencesPath, token, ""); get.Body.String() != put.Body.String() {
		t.Fatalf("read back %s, saved %s", get.Body, put.Body)
	}
	if response := accountRequest(router, http.MethodGet, preferencesPath, otherToken, ""); !strings.Contains(response.Body.String(), "null") {
		t.Fatalf("another account sees %s", response.Body)
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		if response := accountRequest(router, method, preferencesPath, "", ""); response.Code != http.StatusUnauthorized {
			t.Errorf("signed out %s = %d", method, response.Code)
		}
	}
}

func TestPreferencesNoticeAnotherDevice(t *testing.T) {
	user, now := uuid.New(), agentTestNow.Add(1234567*time.Nanosecond)
	store := &preferencesTestStore{adminContractStore: adminContractStore{enabled: true}, saved: map[uuid.UUID]domain.TranslationPreferences{}}
	router := NewRouter(RouterOptions{Config: config.Config{Environment: "test", DatabaseTimeout: time.Second, RateLimitRPS: 1000, RateLimitBurst: 1000}, Store: store, Tokens: agentTestTokenIssuer(), Now: func() time.Time { return now }})
	token := adminAccessToken(t, agentTestTokenIssuer(), user, domain.RoleUser, agentTestNow)
	put := func(target, base string) (int, string, string) {
		t.Helper()
		if base != "" {
			base = `,"base_updated_at":` + base
		}
		response := accountRequest(router, http.MethodPut, preferencesPath, token, `{"start_mode":"solo","language_pairs":[{"source_language":"zh","target_language":"`+target+`"}]`+base+`}`)
		var body struct {
			Preferences struct {
				UpdatedAt json.RawMessage `json:"updated_at"`
			} `json:"preferences"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return response.Code, string(body.Preferences.UpdatedAt), response.Body.String()
	}
	code, first, body := put("en", "")
	if code != http.StatusOK || store.saved[user].UpdatedAt.Nanosecond()%1000 != 0 {
		t.Fatalf("first = %d %s", code, body)
	}
	now = now.Add(time.Second)
	code, second, body := put("ja", first)
	if code != http.StatusOK || second == first {
		t.Fatalf("from the latest = %d %s", code, body)
	}
	if code, _, body = put("ko", first); code != http.StatusConflict || !strings.Contains(body, "conflict") || store.saved[user].LanguagePairs[0].TargetLanguage != "ja" {
		t.Fatalf("from an older one = %d %s, stored %+v", code, body, store.saved[user])
	}
	if code, _, body = put("ko", "null"); code != http.StatusOK {
		t.Fatalf("without a base = %d %s", code, body)
	}
	if code, _, body = put("ko", `"yesterday"`); code != http.StatusBadRequest {
		t.Fatalf("not a time = %d %s", code, body)
	}
}

func TestPreferencesRefuseWhatTheAppCannotShow(t *testing.T) {
	token := adminAccessToken(t, agentTestTokenIssuer(), uuid.New(), domain.RoleUser, agentTestNow)
	pair := func(source, target string) string {
		return `{"source_language":"` + source + `","target_language":"` + target + `"}`
	}
	many := func(n int) string {
		list := make([]string, n)
		for i := range list {
			list[i] = pair("zh", "en-"+strconv.Itoa(1000+i))
		}
		return strings.Join(list, ",")
	}
	body := func(mode, pairs string) string {
		return `{"start_mode":"` + mode + `","language_pairs":[` + pairs + `]}`
	}
	for _, test := range []struct {
		name, body string
		want       int
	}{
		{"most pairs", body("solo", many(domain.MaxPreferredLanguagePairs)), http.StatusOK},
		{"too many pairs", body("solo", many(domain.MaxPreferredLanguagePairs+1)), http.StatusBadRequest},
		{"no pair", body("solo", ""), http.StatusBadRequest},
		{"pairs left out", `{"start_mode":"solo"}`, http.StatusBadRequest},
		{"unknown mode", body("broadcast", pair("zh", "en")), http.StatusBadRequest},
		{"no mode", body("", pair("zh", "en")), http.StatusBadRequest},
		{"same language twice", body("solo", pair("zh", "zh")), http.StatusBadRequest},
		{"empty pair", body("solo", pair("", "")), http.StatusBadRequest},
		{"half a pair", body("solo", pair("zh", "")), http.StatusBadRequest},
		{"not a code", body("solo", pair("zh", "<b>")), http.StatusBadRequest},
		{"twice", body("solo", pair("zh", "en")+","+pair("zh", "en")), http.StatusBadRequest},
		{"twice, turned around", body("solo", pair("zh", "en")+","+pair("en", "zh")), http.StatusBadRequest},
		{"unknown field", `{"start_mode":"solo","language_pairs":[` + pair("zh", "en") + `],"user_id":"x"}`, http.StatusBadRequest},
		{"too large", body("solo", pair("zh", strings.Repeat("e", preferencesBodyLimit))), http.StatusBadRequest},
	} {
		router, store := preferencesRouter()
		response := accountRequest(router, http.MethodPut, preferencesPath, token, test.body)
		if response.Code != test.want || (len(store.saved) == 1) != (test.want == http.StatusOK) {
			t.Errorf("%s: %d %s, stored %d", test.name, response.Code, response.Body, len(store.saved))
		}
	}
}
