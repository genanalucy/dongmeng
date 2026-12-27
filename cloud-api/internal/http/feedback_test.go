package httpapi

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/config"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/dngmeng/cloud-api/internal/historycrypto"
	"github.com/google/uuid"
)

type feedbackTestStore struct {
	adminContractStore
	messages []domain.FeedbackMessage
	err      error
	storage  domain.AccountStorage
	asked    uuid.UUID
}

func (s *feedbackTestStore) CreateFeedbackMessage(_ context.Context, x domain.FeedbackMessage) error {
	if s.err != nil {
		return s.err
	}
	s.messages = append(s.messages, x)
	return nil
}

func (s *feedbackTestStore) ListFeedbackMessages(context.Context, int, int) ([]domain.FeedbackMessage, error) {
	return s.messages, s.err
}

func (s *feedbackTestStore) AccountStorage(_ context.Context, user uuid.UUID) (domain.AccountStorage, error) {
	s.asked = user
	return s.storage, s.err
}

func feedbackRouter(store *feedbackTestStore, edit func(*RouterOptions)) http.Handler {
	options := RouterOptions{Config: config.Config{Environment: "test", DatabaseTimeout: time.Second, RateLimitRPS: 1000, RateLimitBurst: 1000}, Store: store, Tokens: agentTestTokenIssuer(), Now: func() time.Time { return agentTestNow }}
	if edit != nil {
		edit(&options)
	}
	return NewRouter(options)
}

func TestFeedbackIsFiledForTheCaller(t *testing.T) {
	user, id := uuid.New(), uuid.New()
	token := adminAccessToken(t, agentTestTokenIssuer(), user, domain.RoleUser, agentTestNow)
	store := &feedbackTestStore{adminContractStore: adminContractStore{enabled: true}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/feedback", strings.NewReader(`{"id":"`+id.String()+`","message":"  点了说话没反应\n第二行  ","diagnostics":"{\"events\":[]}"}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(domain.HeaderInstallID, "install-test")
	req.Header.Set(domain.HeaderPlatform, "ios")
	req.Header.Set(domain.HeaderAppVersion, "1.4.0 (52)")
	response := httptest.NewRecorder()
	feedbackRouter(store, nil).ServeHTTP(response, req)
	if response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), id.String()) || len(store.messages) != 1 {
		t.Fatalf("response = %d %s, stored %d", response.Code, response.Body, len(store.messages))
	}
	want := domain.FeedbackMessage{ID: id, UserID: user, Message: "点了说话没反应\n第二行", Diagnostics: `{"events":[]}`, Platform: "ios", AppVersion: "1.4.0 (52)", CreatedAt: agentTestNow}
	if store.messages[0] != want {
		t.Fatalf("stored %+v, want %+v", store.messages[0], want)
	}
}

func TestFeedbackRefusesWhatItCannotStore(t *testing.T) {
	token := adminAccessToken(t, agentTestTokenIssuer(), uuid.New(), domain.RoleUser, agentTestNow)
	body := func(message, diagnostics string) string {
		return `{"id":"` + uuid.NewString() + `","message":"` + message + `","diagnostics":"` + diagnostics + `"}`
	}
	for _, test := range []struct {
		name, body string
		want       int
	}{
		{"longest message", body(strings.Repeat("字", domain.FeedbackMaxCharacters), ""), http.StatusCreated},
		{"message too long", body(strings.Repeat("字", domain.FeedbackMaxCharacters+1), ""), http.StatusBadRequest},
		{"blank message", body(`  \n `, ""), http.StatusBadRequest},
		{"NUL", body(`a\u0000b`, ""), http.StatusBadRequest},
		{"longest diagnostics", body("x", strings.Repeat("d", domain.FeedbackMaxDiagnosticsBytes)), http.StatusCreated},
		{"diagnostics too long", body("x", strings.Repeat("d", domain.FeedbackMaxDiagnosticsBytes+1)), http.StatusBadRequest},
		{"no id", `{"message":"x"}`, http.StatusBadRequest},
		{"unknown field", `{"id":"` + uuid.NewString() + `","message":"x","user_id":"y"}`, http.StatusBadRequest},
	} {
		store := &feedbackTestStore{adminContractStore: adminContractStore{enabled: true}}
		response := accountRequest(feedbackRouter(store, nil), http.MethodPost, "/api/v1/feedback", token, test.body)
		if response.Code != test.want || (test.want != http.StatusCreated && len(store.messages) != 0) {
			t.Errorf("%s: %d %s, stored %d", test.name, response.Code, response.Body, len(store.messages))
		}
	}
	store := &feedbackTestStore{adminContractStore: adminContractStore{enabled: true}, err: domain.RateLimitedError{RetryAfterSeconds: 3600}}
	response := accountRequest(feedbackRouter(store, nil), http.MethodPost, "/api/v1/feedback", token, body("x", ""))
	if response.Code != http.StatusTooManyRequests || response.Header().Get("Retry-After") != "3600" {
		t.Errorf("limit = %d, Retry-After %q", response.Code, response.Header().Get("Retry-After"))
	}
	if response = accountRequest(feedbackRouter(store, nil), http.MethodPost, "/api/v1/feedback", "", body("x", "")); response.Code != http.StatusUnauthorized {
		t.Errorf("signed out = %d", response.Code)
	}
}

func TestFeedbackListIsForAdmins(t *testing.T) {
	store := &feedbackTestStore{adminContractStore: adminContractStore{enabled: true}, messages: []domain.FeedbackMessage{{ID: uuid.New(), UserID: uuid.New(), Username: "someone", Message: "坏了", CreatedAt: agentTestNow}}}
	for role, want := range map[domain.Role]int{domain.RoleAdmin: http.StatusOK, domain.RoleUser: http.StatusForbidden} {
		token := adminAccessToken(t, agentTestTokenIssuer(), uuid.New(), role, agentTestNow)
		response := accountRequest(feedbackRouter(store, nil), http.MethodGet, "/api/v1/admin/feedback", token, "")
		if response.Code != want || strings.Contains(response.Body.String(), "坏了") != (want == http.StatusOK) {
			t.Errorf("%s = %d %s", role, response.Code, response.Body)
		}
	}
}

func TestAccountStorageReportsOnlyWhatIsOffered(t *testing.T) {
	user := uuid.New()
	token := adminAccessToken(t, agentTestTokenIssuer(), user, domain.RoleUser, agentTestNow)
	store := &feedbackTestStore{adminContractStore: adminContractStore{enabled: true}, storage: domain.AccountStorage{HistorySessions: 3, HistoryTurns: 41, Recordings: 2, RecordingBytes: 5 << 20}}
	response := accountRequest(feedbackRouter(store, nil), http.MethodGet, "/api/v1/account/storage", token, "")
	if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != `{"history":null,"recordings":null}` || store.asked != user {
		t.Fatalf("nothing offered = %d %s", response.Code, response.Body)
	}
	root := make([]byte, 32)
	if _, err := rand.Read(root); err != nil {
		t.Fatal(err)
	}
	cipher, err := historycrypto.NewCipher(root, 1)
	if err != nil {
		t.Fatal(err)
	}
	router := feedbackRouter(store, func(options *RouterOptions) {
		options.Config.HistoryEnabled = true
		options.HistoryCipher = cipher
		options.Config.RecordingsEnabled = true
		options.Config.RecordingsUserMaxBytes = 2 << 30
		options.Recordings = &RecordingOptions{}
	})
	response = accountRequest(router, http.MethodGet, "/api/v1/account/storage", token, "")
	for _, want := range []string{`"sessions":3`, `"sessions_limit":1000`, `"turns":41`, `"turns_limit":10000`, `"count":2`, `"count_limit":2000`, `"bytes":5242880`, `"bytes_limit":2147483648`} {
		if !strings.Contains(response.Body.String(), want) {
			t.Errorf("missing %s in %d %s", want, response.Code, response.Body)
		}
	}
}
