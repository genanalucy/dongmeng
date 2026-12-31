package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestInternalErrorLogsTheKindOfFailureWithoutItsText(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	defer slog.SetDefault(previous)

	database := &pgconn.PgError{Code: "23514", TableName: "refresh_tokens", ConstraintName: "refresh_tokens_revoked_valid", Message: "row someone@example.test", Detail: "secret detail"}
	for _, test := range []struct {
		err  error
		want []string
	}{
		{fmt.Errorf("wrapped: %w", database), []string{`"sqlstate":"23514"`, `"constraint":"refresh_tokens_revoked_valid"`, `"request_id"`}},
		{context.DeadlineExceeded, []string{`"kind":"timeout"`}},
		{fmt.Errorf("token abc"), []string{`"kind":"*errors.errorString"`}},
		{nil, []string{`"kind":"<nil>"`}},
	} {
		log.Reset()
		response := httptest.NewRecorder()
		domainError(response, httptest.NewRequest(http.MethodGet, "/x", nil), test.err)
		if response.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", response.Code)
		}
		for _, want := range test.want {
			if !strings.Contains(log.String(), want) {
				t.Errorf("missing %s in %s", want, log.String())
			}
		}
		for _, secret := range []string{"someone@example.test", "secret detail", "token abc"} {
			if strings.Contains(log.String(), secret) || strings.Contains(response.Body.String(), secret) {
				t.Errorf("%q leaked", secret)
			}
		}
	}

	// A client that went away is not a server failure.
	log.Reset()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	internalError(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil).WithContext(ctx), ctx.Err())
	if log.Len() != 0 {
		t.Errorf("logged %s", log.String())
	}
}

func TestRecovererLogsWhereItCrashedButNotTheValue(t *testing.T) {
	for name, test := range map[string]struct {
		crash func()
		want  string
	}{
		"runtime error": {func() { _ = strings.Split("a", ",")[len(t.Name())] }, "index out of range"},
		"own value":     {func() { panic("someone@example.test") }, `"cause":"string"`},
	} {
		var log bytes.Buffer
		handler := Recoverer(slog.New(slog.NewJSONHandler(&log, nil)))(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { test.crash() }))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/x", nil))
		if response.Code != http.StatusInternalServerError || !strings.Contains(log.String(), test.want) || !strings.Contains(log.String(), "response_test.go") {
			t.Errorf("%s: %d %s", name, response.Code, log.String())
		}
		if strings.Contains(log.String()+response.Body.String(), "someone@example.test") {
			t.Errorf("%s: the value leaked", name)
		}
	}
}
