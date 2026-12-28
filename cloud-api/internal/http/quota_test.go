package httpapi

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/config"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// quotaTestStore serves one entitlement and counts speech seconds in memory.
type quotaTestStore struct {
	agentContractStore
	plan      domain.QuotaEntitlement
	planErr   error
	used      int64
	user      uuid.UUID
	since     time.Time
	until     time.Time
	recorded  map[uuid.UUID]int
	recordErr error
	ident     []uuid.UUID
	entitled  domain.Entitlement
}

func (s *quotaTestStore) QuotaEntitlement(_ context.Context, user uuid.UUID, _ time.Time) (domain.QuotaEntitlement, error) {
	s.user = user
	return s.plan, s.planErr
}

func (s *quotaTestStore) SpeechSeconds(_ context.Context, _ uuid.UUID, since, until time.Time) (int64, error) {
	s.since, s.until = since, until
	return s.used, nil
}

func (s *quotaTestStore) RecordSessionAudio(_ context.Context, user, session, jti, connection uuid.UUID, seconds int, _ time.Time) error {
	if s.recordErr != nil {
		return s.recordErr
	}
	s.ident = []uuid.UUID{user, session, jti}
	if s.recorded == nil {
		s.recorded = map[uuid.UUID]int{}
	}
	s.recorded[connection] = seconds
	return nil
}

func (s *quotaTestStore) ActiveEntitlement(context.Context, uuid.UUID, time.Time) (domain.Entitlement, error) {
	return s.entitled, nil
}

// threeHours is fixed so that changing the default plans changes no test here.
var threeHours = domain.QuotaLimits{"pro": 3 * 3600}

func newQuotaRouter(store *quotaTestStore, limits domain.QuotaLimits) http.Handler {
	cfg := config.Config{Environment: "test", DatabaseTimeout: time.Second, RateLimitRPS: 1000, RateLimitBurst: 1000, AgentServiceToken: testAgentServiceToken, QuotaLimits: limits}
	return NewRouter(RouterOptions{Config: cfg, Store: store, Tokens: agentTestTokenIssuer(), Now: func() time.Time { return agentTestNow }})
}

func proStore(used int64) *quotaTestStore {
	store := &quotaTestStore{used: used, plan: domain.QuotaEntitlement{Plan: "pro", StartsAt: agentTestNow.AddDate(0, 0, -10), ExpiresAt: agentTestNow.AddDate(0, 0, 20)}}
	store.enabled = true
	store.stateResult = agentActiveState()
	return store
}

func TestAccountQuotaReportsTheCurrentMonth(t *testing.T) {
	user := uuid.New()
	token := adminAccessToken(t, agentTestTokenIssuer(), user, domain.RoleUser, agentTestNow)
	store := proStore(8640)
	response := accountRequest(newQuotaRouter(store, threeHours), http.MethodGet, "/api/v1/account/quota", token, "")
	if response.Code != http.StatusOK || store.user != user || !store.since.Equal(store.plan.StartsAt) || !store.until.Equal(store.plan.ExpiresAt) {
		t.Fatalf("response = %d %s, window %s to %s", response.Code, response.Body, store.since, store.until)
	}
	for _, want := range []string{`"plan":"pro"`, `"seconds_total":10800`, `"seconds_used":8640`, `"credits_total":10800`, `"credits_used":8640`, `"period_end":"2026-09-16T12:00:00Z"`} {
		if !strings.Contains(response.Body.String(), want) {
			t.Errorf("missing %s in %s", want, response.Body)
		}
	}
	// No limit: no totals. No plan: no_entitlement. Switched off: no route.
	response = accountRequest(newQuotaRouter(proStore(1), domain.QuotaLimits{"pro": 0}), http.MethodGet, "/api/v1/account/quota", token, "")
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "_total") {
		t.Errorf("unlimited = %d %s", response.Code, response.Body)
	}
	store = proStore(0)
	store.planErr = domain.ErrNoEntitlement
	response = accountRequest(newQuotaRouter(store, threeHours), http.MethodGet, "/api/v1/account/quota", token, "")
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "no_entitlement") {
		t.Errorf("no plan = %d %s", response.Code, response.Body)
	}
	if response = accountRequest(newQuotaRouter(proStore(0), nil), http.MethodGet, "/api/v1/account/quota", token, ""); response.Code != http.StatusNotFound {
		t.Errorf("switched off = %d", response.Code)
	}
}

func TestNewSessionIsRefusedOnceTheAllowanceIsUsedUp(t *testing.T) {
	user := uuid.New()
	token := adminAccessToken(t, agentTestTokenIssuer(), user, domain.RoleUser, agentTestNow)
	body := `{"install_id":"install-test"}`
	store := proStore(10800)
	store.entitled = domain.Entitlement{ID: uuid.New(), UserID: user, Kind: "subscription", StartsAt: store.plan.StartsAt, ExpiresAt: store.plan.ExpiresAt}
	response := accountRequest(newQuotaRouter(store, threeHours), http.MethodPost, "/api/v1/translation-sessions", token, body)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "quota_exhausted") {
		t.Fatalf("response = %d %s", response.Code, response.Body)
	}
}

func agentReport(router http.Handler, token, connection, seconds string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, AgentInternalAuthorizePath, strings.NewReader(`{"token":"`+token+`"}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testAgentServiceToken)
	if connection != "" {
		req.Header.Set(agentConnectionHeader, connection)
		req.Header.Set(agentAudioSecondsHeader, seconds)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	return response
}

func TestAgentReportIsRecordedAndEndsARunningTranslation(t *testing.T) {
	token := agentTestToken(t, agentTestTokenIssuer())
	connection := uuid.New()
	for _, tt := range []struct {
		name string
		used int64
		want string
	}{
		{"within the allowance", 10799, `"active":true`},
		{"inside the grace minute", 10859, `"active":true`},
		{"past the grace minute", 10860, `"reason":"quota_exhausted"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := proStore(tt.used)
			response := agentReport(newQuotaRouter(store, threeHours), token, connection.String(), "37")
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), tt.want) {
				t.Fatalf("response = %d %s, want %s", response.Code, response.Body, tt.want)
			}
			state := agentActiveState()
			if store.recorded[connection] != 37 || store.ident[0] != state.UserID || store.ident[1] != state.SessionID || store.ident[2] != state.JTI {
				t.Fatalf("recorded = %v for %v", store.recorded, store.ident)
			}
		})
	}
}

func TestAgentReportStillCountsAfterTheSessionEnded(t *testing.T) {
	store := proStore(0)
	ended := agentActiveState()
	ended.Active, ended.TerminationReason = false, domain.TerminationEnded
	store.stateResult = ended
	response := agentReport(newQuotaRouter(store, nil), agentTestToken(t, agentTestTokenIssuer()), uuid.NewString(), "5")
	if !strings.Contains(response.Body.String(), `"reason":"ended"`) || len(store.recorded) != 1 {
		t.Fatalf("response = %s, recorded = %v", response.Body, store.recorded)
	}
}

func TestMeteringProblemsNeverStopATranslation(t *testing.T) {
	token := agentTestToken(t, agentTestTokenIssuer())
	for _, headers := range [][2]string{{"", ""}, {"not-a-uuid", "5"}, {uuid.NewString(), "-5"}, {uuid.NewString(), "99999999"}, {uuid.NewString(), "x"}} {
		store := proStore(0)
		if response := agentReport(newQuotaRouter(store, threeHours), token, headers[0], headers[1]); !strings.Contains(response.Body.String(), `"active":true`) || len(store.recorded) != 0 {
			t.Errorf("headers %v: %s, recorded %v", headers, response.Body, store.recorded)
		}
	}
	store := proStore(0)
	store.recordErr, store.planErr = errors.New("database down"), errors.New("database down")
	if response := agentReport(newQuotaRouter(store, threeHours), token, uuid.NewString(), "5"); !strings.Contains(response.Body.String(), `"active":true`) {
		t.Errorf("store failure: %s", response.Body)
	}
}

// A named connection without a total has used nothing new, so neither the
// meter nor the allowance is touched. A first check names no connection.
func TestAllowanceIsCheckedOnlyWhenSomethingWasUsed(t *testing.T) {
	token := agentTestToken(t, agentTestTokenIssuer())
	for _, tt := range []struct{ connection, want string }{
		{uuid.NewString(), `"active":true`},
		{"", `"reason":"quota_exhausted"`},
	} {
		store := proStore(10860)
		response := agentReport(newQuotaRouter(store, threeHours), token, tt.connection, "")
		if !strings.Contains(response.Body.String(), tt.want) || len(store.recorded) != 0 {
			t.Errorf("connection %q: %s, recorded %v", tt.connection, response.Body, store.recorded)
		}
	}
}

// The once-a-second check stays out of the log while it is answered; anything
// else about it is still written down.
func TestAnsweredAgentChecksStayOutOfTheAccessLog(t *testing.T) {
	var log bytes.Buffer
	handler := chi.NewRouter()
	handler.Use(AccessLog(slog.New(slog.NewTextHandler(&log, nil))))
	status := http.StatusOK
	answer := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }
	handler.Post(AgentInternalAuthorizePath, answer)
	handler.Post("/other", answer)
	lines := func(path string) int {
		log.Reset()
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, path, nil))
		return strings.Count(log.String(), "http request")
	}
	if check, other := lines(AgentInternalAuthorizePath), lines("/other"); check != 0 || other != 1 {
		t.Fatalf("logged %d answered checks and %d other requests, want 0 and 1", check, other)
	}
	status = http.StatusServiceUnavailable
	if lines(AgentInternalAuthorizePath) != 1 {
		t.Fatal("a failed check was not logged")
	}
}
