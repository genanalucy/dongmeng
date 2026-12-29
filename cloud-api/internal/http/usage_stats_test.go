package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

type usageStatsTestStore struct {
	accountTestStore
	sessions   []domain.UsageStatsSession
	statsUser  uuid.UUID
	statsSince time.Time
	statsUntil time.Time
	statsLimit int
	statsCalls int
	listed     []domain.UsageSession
	listUser   uuid.UUID
	listFilter domain.UsageSessionsFilter
	listCalls  int
}

func (s *usageStatsTestStore) ListUsageSessions(_ context.Context, user uuid.UUID, filter domain.UsageSessionsFilter) ([]domain.UsageSession, error) {
	s.listUser, s.listFilter = user, filter
	s.listCalls++
	if len(s.listed) > filter.Limit {
		return s.listed[:filter.Limit], nil
	}
	return s.listed, nil
}

func (s *usageStatsTestStore) ListUsageStatsSessions(_ context.Context, user uuid.UUID, since, until time.Time, limit int) ([]domain.UsageStatsSession, error) {
	s.statsUser, s.statsSince, s.statsUntil, s.statsLimit = user, since, until, limit
	s.statsCalls++
	return s.sessions, nil
}

func newUsageStatsRouter(t *testing.T, store *usageStatsTestStore) (http.Handler, string, time.Time) {
	t.Helper()
	_, issuer, now := newAdminContractRouter(t, &store.adminContractStore)
	router := NewRouter(RouterOptions{Config: configForTest(), Store: store, Tokens: issuer, Now: func() time.Time { return now }})
	return router, adminAccessToken(t, issuer, store.statsOwner(), domain.RoleUser, now), now
}

var usageStatsOwner = uuid.New()

func (s *usageStatsTestStore) statsOwner() uuid.UUID { return usageStatsOwner }

func TestAccountUsageStatsValidatesQuery(t *testing.T) {
	store := &usageStatsTestStore{accountTestStore: accountTestStore{adminContractStore: adminContractStore{enabled: true}}}
	router, token, now := newUsageStatsRouter(t, store)
	tomorrow := now.UTC().AddDate(0, 0, 2).Format(time.DateOnly)
	for _, query := range []string{"", "days=0", "days=372", "days=seven", "days=7&tz=Local", "days=7&tz=Mars/Olympus", "days=7&end=2026-13-01", "days=7&end=" + tomorrow, "days=7&previous_days=0", "days=7&previous_days=372", "days=7&previous_days=week"} {
		response := accountRequest(router, http.MethodGet, "/api/v1/account/usage/stats?"+query, token, "")
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "invalid_request") {
			t.Fatalf("%q = %d %s", query, response.Code, response.Body.String())
		}
	}
	if store.statsCalls != 0 {
		t.Fatal("invalid queries reached the store")
	}
	if response := accountRequest(router, http.MethodGet, "/api/v1/account/usage/stats?days=7", "", ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d", response.Code)
	}
}

func TestAccountUsageStatsSummarizesTheCallersWindow(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Skip("time zone database unavailable")
	}
	store := &usageStatsTestStore{accountTestStore: accountTestStore{adminContractStore: adminContractStore{enabled: true}}}
	router, token, now := newUsageStatsRouter(t, store)
	store.sessions = []domain.UsageStatsSession{
		{StartedAt: now.Add(-time.Minute), AudioSeconds: 120, SourceLanguage: "zh", TargetLanguage: "en"},
		{StartedAt: now.Add(-49 * time.Hour), AudioSeconds: 60},
	}
	response := accountRequest(router, http.MethodGet, "/api/v1/account/usage/stats?days=7&tz=Asia/Shanghai", token, "")
	if response.Code != http.StatusOK {
		t.Fatalf("stats = %d %s", response.Code, response.Body.String())
	}
	local := now.In(shanghai)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, shanghai)
	if store.statsUser != usageStatsOwner || !store.statsSince.Equal(today.AddDate(0, 0, -6)) || !store.statsUntil.Equal(today.AddDate(0, 0, 1)) || store.statsLimit != domain.MaxUsageStatsSessions+1 {
		t.Fatalf("store query = %s %s..%s limit %d", store.statsUser, store.statsSince, store.statsUntil, store.statsLimit)
	}
	var body domain.UsageStats
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if pair := body.Languages[0]; len(pair.Days) != 7 || pair.Days[6] != 120 || pair.Hours[now.In(shanghai).Add(-time.Minute).Hour()] != 120 {
		t.Fatalf("pair breakdown = %+v", pair)
	}
	if body.TimeZone != "Asia/Shanghai" || len(body.Days) != 7 || body.To != today.Format(time.DateOnly) || body.Totals.Seconds != 180 || body.Totals.Sessions != 2 || body.UnknownLanguageSeconds != 60 || len(body.Languages) != 1 {
		t.Fatalf("body = %+v", body)
	}
	assertJSONSchema(t, response.Body.Bytes(), object(map[string]jsonSchema{
		"time_zone": {}, "from": {}, "to": {}, "truncated": {}, "unknown_language_seconds": {}, "hours": array(jsonSchema{}),
		"totals":    object(map[string]jsonSchema{"seconds": {}, "sessions": {}, "active_days": {}, "longest_streak_days": {}, "current_streak_days": {}}),
		"days":      array(object(map[string]jsonSchema{"date": {}, "seconds": {}, "sessions": {}})),
		"languages": array(object(map[string]jsonSchema{"source_language": {}, "target_language": {}, "seconds": {}, "sessions": {}, "days": array(jsonSchema{}), "hours": array(jsonSchema{})})),
	}))

	if strings.Contains(response.Body.String(), `"previous"`) {
		t.Fatal("previous totals without previous_days")
	}

	// A past end date moves the whole window back; tz defaults to UTC.
	response = accountRequest(router, http.MethodGet, "/api/v1/account/usage/stats?days=30&end=2026-01-31", token, "")
	if response.Code != http.StatusOK || !store.statsSince.Equal(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)) || !store.statsUntil.Equal(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("past window = %d %s..%s", response.Code, store.statsSince, store.statsUntil)
	}
}

// grantingAuthorizer grants every session and records the language pair it
// was asked to store with it.
type grantingAuthorizer struct {
	authService
	session uuid.UUID
	calls   *[]string
}

func (g grantingAuthorizer) CreateTranslationSessionWithLanguages(_ context.Context, user uuid.UUID, install, source, target string, now time.Time) (auth.TranslationGrant, error) {
	*g.calls = append(*g.calls, user.String()+" "+source+">"+target)
	return auth.TranslationGrant{Session: domain.TranslationSession{ID: g.session, UserID: user, InstallID: install, ExpiresAt: now.Add(time.Hour), SourceLanguage: source, TargetLanguage: target}, Token: "grant"}, nil
}

// The language pair only feeds statistics: a valid pair is created with the
// session, and a missing or unacceptable one is dropped without refusing it.
func TestTranslationSessionStoresOnlyAValidLanguagePair(t *testing.T) {
	owner, session := uuid.New(), uuid.New()
	var calls []string
	handler := api{store: &usageStatsTestStore{}, authorizer: grantingAuthorizer{session: session, calls: &calls}, now: func() time.Time { return time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC) }}
	post := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/translation-sessions", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request = request.WithContext(context.WithValue(request.Context(), principalKey{}, principal{id: owner, role: "user"}))
		response := httptest.NewRecorder()
		handler.session(response, request)
		return response
	}
	if response := post(`{"install_id":"ios-install-0001","source_language":"zh","target_language":"fil"}`); response.Code != http.StatusCreated {
		t.Fatalf("valid pair = %d %s", response.Code, response.Body.String())
	}
	if want := owner.String() + " zh>fil"; len(calls) != 1 || calls[0] != want {
		t.Fatalf("created with = %v, want %s", calls, want)
	}
	for _, body := range []string{
		`{"install_id":"ios-install-0001"}`,
		`{"install_id":"ios-install-0001","source_language":"zh"}`,
		`{"install_id":"ios-install-0001","source_language":"auto","target_language":"en"}`,
		`{"install_id":"ios-install-0001","source_language":"zh","target_language":"en;drop"}`,
	} {
		if response := post(body); response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), `"token":"grant"`) {
			t.Fatalf("%s = %d %s", body, response.Code, response.Body.String())
		}
	}
	for _, call := range calls[1:] {
		if call != owner.String()+" >" {
			t.Fatalf("an invalid pair reached the session: %v", calls)
		}
	}
}

func TestAccountUsageStatsComparesWithThePreviousWindow(t *testing.T) {
	store := &usageStatsTestStore{accountTestStore: accountTestStore{adminContractStore: adminContractStore{enabled: true}}}
	router, token, _ := newUsageStatsRouter(t, store)
	at := func(day int) time.Time { return time.Date(2026, 8, day, 10, 0, 0, 0, time.UTC) }
	store.sessions = []domain.UsageStatsSession{
		{StartedAt: at(25), AudioSeconds: 600},
		{StartedAt: at(20), AudioSeconds: 300}, // previous week
		{StartedAt: at(20), AudioSeconds: 60},  // previous week, same day
		{StartedAt: at(17), AudioSeconds: 120}, // previous week's first day
		{StartedAt: at(16), AudioSeconds: 999}, // before both windows
	}
	// This week so far (Mon 24 – Thu 27 August) against all of last week (Mon 17 – Sun 23).
	response := accountRequest(router, http.MethodGet, "/api/v1/account/usage/stats?days=4&end=2026-08-27&previous_days=7", token, "")
	if response.Code != http.StatusOK {
		t.Fatalf("stats = %d %s", response.Code, response.Body.String())
	}
	if !store.statsSince.Equal(time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)) || !store.statsUntil.Equal(time.Date(2026, 8, 28, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("one query covers both windows: %s..%s", store.statsSince, store.statsUntil)
	}
	var body domain.UsageStats
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	want := domain.UsageStatsPrevious{From: "2026-08-17", To: "2026-08-23", Seconds: 480, Sessions: 3, ActiveDays: 2}
	if body.Totals.Seconds != 600 || body.From != "2026-08-24" || body.Previous == nil || *body.Previous != want {
		t.Fatalf("totals = %+v, previous = %+v", body.Totals, body.Previous)
	}
	assertJSONSchema(t, response.Body.Bytes(), object(map[string]jsonSchema{
		"time_zone": {}, "from": {}, "to": {}, "truncated": {}, "unknown_language_seconds": {}, "hours": array(jsonSchema{}),
		"totals":    object(map[string]jsonSchema{"seconds": {}, "sessions": {}, "active_days": {}, "longest_streak_days": {}, "current_streak_days": {}}),
		"days":      array(object(map[string]jsonSchema{"date": {}, "seconds": {}, "sessions": {}})),
		"languages": array(object(map[string]jsonSchema{"source_language": {}, "target_language": {}, "seconds": {}, "sessions": {}, "days": array(jsonSchema{}), "hours": array(jsonSchema{})})),
		"previous":  object(map[string]jsonSchema{"from": {}, "to": {}, "seconds": {}, "sessions": {}, "active_days": {}}),
	}))
}

func TestAccountUsageSessionsValidatesQuery(t *testing.T) {
	store := &usageStatsTestStore{accountTestStore: accountTestStore{adminContractStore: adminContractStore{enabled: true}}}
	router, token, now := newUsageStatsRouter(t, store)
	today := now.UTC().Format(time.DateOnly)
	tomorrow := now.UTC().AddDate(0, 0, 2).Format(time.DateOnly)
	monthAgo := now.UTC().AddDate(0, 0, -domain.MaxUsageSessionsDays).Format(time.DateOnly)
	for _, query := range []string{
		"", "from=" + today, "to=" + today, "from=2026-02-30&to=" + today, "from=" + today + "&to=" + tomorrow,
		"from=" + today + "&to=" + now.UTC().AddDate(0, 0, -1).Format(time.DateOnly), // to before from
		"from=" + monthAgo + "&to=" + today,                                          // 32 days
		"from=2026-03-01&to=2026-04-01&tz=America/New_York",                          // 32 days, one of them 23 hours long
		"from=" + today + "&to=" + today + "&tz=Local",
		"from=" + today + "&to=" + today + "&source_language=zh",
		"from=" + today + "&to=" + today + "&source_language=zh&target_language=en;drop",
		"from=" + today + "&to=" + today + "&limit=0", "from=" + today + "&to=" + today + "&limit=501", "from=" + today + "&to=" + today + "&limit=all",
	} {
		response := accountRequest(router, http.MethodGet, "/api/v1/account/usage/sessions?"+query, token, "")
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "invalid_request") {
			t.Fatalf("%q = %d %s", query, response.Code, response.Body.String())
		}
	}
	if store.listCalls != 0 {
		t.Fatal("invalid queries reached the store")
	}
	// 31 calendar days are allowed even when daylight saving makes them an hour short.
	if response := accountRequest(router, http.MethodGet, "/api/v1/account/usage/sessions?from=2026-03-01&to=2026-03-31&tz=America/New_York", token, ""); response.Code != http.StatusOK {
		t.Fatalf("31 days across a DST change = %d %s", response.Code, response.Body.String())
	}
	if response := accountRequest(router, http.MethodGet, "/api/v1/account/usage/sessions?from="+today+"&to="+today, "", ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d", response.Code)
	}
}

func TestAccountUsageSessionsListsOnePairBetweenLocalDates(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Skip("time zone database unavailable")
	}
	store := &usageStatsTestStore{accountTestStore: accountTestStore{adminContractStore: adminContractStore{enabled: true}}}
	router, token, _ := newUsageStatsRouter(t, store)
	ended := time.Date(2026, 8, 25, 12, 18, 0, 0, time.UTC)
	store.listed = []domain.UsageSession{
		{SessionID: uuid.New(), StartedAt: time.Date(2026, 8, 25, 12, 12, 0, 0, time.UTC), EndedAt: &ended, AudioSeconds: 360, SourceLanguage: "zh", TargetLanguage: "en"},
		{SessionID: uuid.New(), StartedAt: time.Date(2026, 8, 24, 6, 37, 0, 0, time.UTC), AudioSeconds: 360, SourceLanguage: "zh", TargetLanguage: "en"},
		{SessionID: uuid.New(), StartedAt: time.Date(2026, 8, 24, 2, 0, 0, 0, time.UTC), AudioSeconds: 60, SourceLanguage: "zh", TargetLanguage: "en"},
	}
	// Monday 17 – Sunday 23 August in Shanghai, zh → en, two per page.
	response := accountRequest(router, http.MethodGet, "/api/v1/account/usage/sessions?from=2026-08-17&to=2026-08-23&tz=Asia/Shanghai&source_language=zh&target_language=en&limit=2", token, "")
	if response.Code != http.StatusOK {
		t.Fatalf("sessions = %d %s", response.Code, response.Body.String())
	}
	want := domain.UsageSessionsFilter{
		Since: time.Date(2026, 8, 17, 0, 0, 0, 0, shanghai), Until: time.Date(2026, 8, 24, 0, 0, 0, 0, shanghai),
		SourceLanguage: "zh", TargetLanguage: "en", Limit: 3,
	}
	if store.listUser != usageStatsOwner || !store.listFilter.Since.Equal(want.Since) || !store.listFilter.Until.Equal(want.Until) ||
		store.listFilter.SourceLanguage != "zh" || store.listFilter.TargetLanguage != "en" || store.listFilter.Limit != 3 {
		t.Fatalf("store filter = %s %+v", store.listUser, store.listFilter)
	}
	var body struct {
		TimeZone  string                `json:"time_zone"`
		From      string                `json:"from"`
		To        string                `json:"to"`
		Sessions  []domain.UsageSession `json:"sessions"`
		Truncated bool                  `json:"truncated"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.TimeZone != "Asia/Shanghai" || body.From != "2026-08-17" || body.To != "2026-08-23" || len(body.Sessions) != 2 || !body.Truncated || body.Sessions[0].EndedAt == nil || body.Sessions[1].EndedAt != nil {
		t.Fatalf("body = %+v", body)
	}
	assertJSONSchema(t, response.Body.Bytes(), object(map[string]jsonSchema{
		"time_zone": {}, "from": {}, "to": {}, "truncated": {},
		"sessions": array(object(map[string]jsonSchema{"session_id": {}, "started_at": {}, "ended_at": {}, "audio_seconds": {}, "source_language": {}, "target_language": {}})),
	}))

	// Without a pair, every billed session of the day; tz defaults to UTC and limit to 200.
	response = accountRequest(router, http.MethodGet, "/api/v1/account/usage/sessions?from=2026-08-24&to=2026-08-24", token, "")
	if response.Code != http.StatusOK || store.listFilter.SourceLanguage != "" || store.listFilter.Limit != 201 ||
		!store.listFilter.Since.Equal(time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)) || !store.listFilter.Until.Equal(time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("all pairs = %d %+v", response.Code, store.listFilter)
	}
	if strings.Contains(response.Body.String(), `"truncated":true`) {
		t.Fatal("three sessions under the default limit were reported as truncated")
	}
}

// The day the clocks change has no midnight in Chile. Asking for it, for the
// days that end there, or for the ones before must still mean that day.
func TestAccountUsageDatesWithoutMidnight(t *testing.T) {
	santiago, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Skip("time zone database unavailable")
	}
	store := &usageStatsTestStore{}
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	handler := api{store: store, now: func() time.Time { return now }}
	get := func(handle http.HandlerFunc, query string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/?tz=America/Santiago&"+query, nil)
		request = request.WithContext(context.WithValue(request.Context(), principalKey{}, principal{id: usageStatsOwner, role: "user"}))
		response := httptest.NewRecorder()
		handle(response, request)
		return response
	}
	changed := time.Date(2026, 9, 6, 1, 0, 0, 0, santiago)
	next := time.Date(2026, 9, 7, 0, 0, 0, 0, santiago)

	response := get(handler.accountUsageSessions, "from=2026-09-06&to=2026-09-06")
	if response.Code != http.StatusOK || !store.listFilter.Since.Equal(changed) || !store.listFilter.Until.Equal(next) || !strings.Contains(response.Body.String(), `"from":"2026-09-06"`) {
		t.Fatalf("one day = %d %s..%s %s", response.Code, store.listFilter.Since, store.listFilter.Until, response.Body.String())
	}
	if response := get(handler.accountUsageSessions, "from=2026-08-05&to=2026-09-05"); response.Code != http.StatusBadRequest {
		t.Fatalf("32 days = %d", response.Code)
	}
	if response := get(handler.accountUsageSessions, "from=2026-08-06&to=2026-09-05"); response.Code != http.StatusOK || !store.listFilter.Until.Equal(changed) {
		t.Fatalf("31 days = %d, until %s", response.Code, store.listFilter.Until)
	}

	store.sessions = []domain.UsageStatsSession{{StartedAt: changed.Add(time.Hour), AudioSeconds: 60}}
	var body domain.UsageStats
	response = get(handler.accountUsageStats, "days=1&end=2026-09-06")
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.From != "2026-09-06" || body.To != "2026-09-06" || body.Totals.Seconds != 60 {
		t.Fatalf("that day = %d %s", response.Code, response.Body.String())
	}
	response = get(handler.accountUsageStats, "days=1&end=2026-09-07&previous_days=1")
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Previous == nil || body.Previous.From != "2026-09-06" || body.Previous.To != "2026-09-06" || body.Previous.Seconds != 60 {
		t.Fatalf("the day after = %d %s", response.Code, response.Body.String())
	}
}
