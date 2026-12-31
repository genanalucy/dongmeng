package httpapi

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/config"
	"github.com/dngmeng/cloud-api/internal/domain"
)

func TestClientInfoTakesOnlyTheAppAndItsSystem(t *testing.T) {
	for agent, want := range map[string][3]string{
		"LiveTrans/1 CFNetwork/3860.100.1 Darwin/25.1.0":                     {"ios", "1", "Darwin 25.1"},
		"LiveTrans/0.1.0+ba9a8ec (iOS 26.1)":                                 {"ios", "0.1.0+ba9a8ec", "iOS 26.1"},
		"LiveTrans/1.4 (Android 15)":                                         {"android", "1.4", "Android 15"},
		"okhttp/4.12.0":                                                      {"android", "", ""},
		"Dalvik/2.1.0 (Linux; U; Android 14; Somebody's phone Build/UP1A.1)": {"android", "", "Android 14"},
		"Mozilla/5.0 (Linux; Android 14; K) AppleWebKit/537.36":              {"web", "", "Android 14"},
		"curl/8.5.0":                        {"other", "", ""},
		"LiveTrans/somebody@example.com":    {"other", "", ""},
		"LiveTrans/1\nlevel=ERROR (iOS 26)": {"other", "", "iOS 26"},
		"":                                  {},
	} {
		kind, version, system := clientInfo(agent)
		if got := [3]string{kind, version, system}; got != want {
			t.Errorf("%q: got %q, want %q", agent, got, want)
		}
	}
}

// Six refused sign-ins in a row said nothing but "401".
func TestTheLogSaysWhichAppWasRefusedAndWhy(t *testing.T) {
	hash, err := auth.HashPassword("Aa123456")
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	store := &adminContractStore{enabled: true}
	router := NewRouter(RouterOptions{
		Config: config.Config{Environment: "test", DatabaseTimeout: time.Second, RateLimitRPS: 1000, RateLimitBurst: 1000},
		Store:  store, Logger: slog.New(slog.NewTextHandler(&log, nil)),
	})
	login := func(identifier string) string {
		log.Reset()
		request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"identifier":"`+identifier+`","password":"Secret123"}`))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("User-Agent", "LiveTrans/0.1.0 (iOS 26.1; Somebody's phone)")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized || strings.Contains(response.Body.String(), "reason") || !strings.Contains(response.Body.String(), "invalid_credentials") {
			t.Fatalf("%d %s", response.Code, response.Body)
		}
		return log.String()
	}
	expect := func(line, reason string) {
		t.Helper()
		if !strings.Contains(line, `code=invalid_credentials reason=`+reason+` client=ios app_version=0.1.0 os="iOS 26.1"`) {
			t.Errorf("want reason %s: %s", reason, line)
		}
		for _, private := range []string{"alice", "Secret", "Somebody", "192.0.2.1"} {
			if strings.Contains(line, private) {
				t.Errorf("%s is in the log: %s", private, line)
			}
		}
	}
	expect(login("alice_01"), "no_account")
	expect(login("alice 01!"), "no_such_name")
	store.phoneUser, store.phoneHash = domain.User{ID: uuid.New(), Username: "alice_01", Role: string(domain.RoleUser)}, hash
	expect(login("alice_01"), "wrong_password")
}
