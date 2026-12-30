//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/config"
	httpapi "github.com/dngmeng/cloud-api/internal/http"
	"github.com/dngmeng/cloud-api/internal/migrate"
	"github.com/dngmeng/cloud-api/internal/store"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A sign-in lasts 90 days without being used, 30 for administrators, and each
// refresh starts the time again. Somebody who signed in under the old 30 days
// gets the 90 with the next refresh, without signing in again.
func TestSignInLifetime(t *testing.T) {
	url := isolatedPostgresTestDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := migrate.Run(ctx, migrate.Config{DatabaseURL: url, Directory: repositoryMigrationDirectory(t), Schema: "public"}); err != nil {
		t.Fatal("apply migrations")
	}
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal("open store")
	}
	t.Cleanup(db.Close)
	raw, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal("open fixture pool")
	}
	t.Cleanup(raw.Close)
	hash, err := auth.HashPassword("lifetime-password-1")
	if err != nil {
		t.Fatal(err)
	}

	const day = 24 * time.Hour
	start := time.Now().UTC().Truncate(time.Second)
	now := start
	router := httpapi.NewRouter(httpapi.RouterOptions{
		Config: config.Config{Environment: "test", DatabaseTimeout: 5 * time.Second, RateLimitRPS: 1000, RateLimitBurst: 1000}, Store: db, Now: func() time.Time { return now },
		Tokens: auth.TokenIssuer{Issuer: "integration", Audience: "integration", SessionAudience: "integration-agent", AccessSecret: bytes.Repeat([]byte("a"), auth.MinimumSecretBytes), SessionSecret: bytes.Repeat([]byte("s"), auth.MinimumSecretBytes)},
	})
	post := func(path, body string) (int, string) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/"+path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		var pair struct {
			RefreshToken string `json:"refresh_token"`
		}
		_ = json.Unmarshal(response.Body.Bytes(), &pair)
		return response.Code, pair.RefreshToken
	}
	lasts := func(token string) time.Duration {
		t.Helper()
		var expires time.Time
		if err := raw.QueryRow(ctx, `SELECT expires_at FROM refresh_tokens WHERE token_hash=$1`, auth.HashSecret(token)).Scan(&expires); err != nil {
			t.Fatal("read the sign-in")
		}
		return expires.Sub(now)
	}

	for role, want := range map[string]time.Duration{"user": 90 * day, "admin": 30 * day} {
		t.Run(role, func(t *testing.T) {
			now = start
			email := integrationEmail()
			if _, err := raw.Exec(ctx, `INSERT INTO users(email,password_hash,role) VALUES($1,$2,$3)`, email, hash, role); err != nil {
				t.Fatal("insert user")
			}
			t.Cleanup(func() { _, _ = raw.Exec(context.Background(), `DELETE FROM users WHERE email=$1`, email) })
			login := func() string {
				t.Helper()
				code, token := post("login", `{"identifier":"`+email+`","password":"lifetime-password-1"}`)
				if code != http.StatusOK || lasts(token) != want {
					t.Fatalf("login = %d, lasts %s, want %s", code, lasts(token), want)
				}
				return token
			}
			refresh := func(token string) (int, string) {
				t.Helper()
				return post("refresh", `{"refresh_token":"`+token+`"}`)
			}

			token := login()
			for range 2 { // the time starts again with every refresh
				now = now.Add(want - time.Minute)
				code, next := refresh(token)
				if code != http.StatusOK || lasts(next) != want {
					t.Fatalf("refresh just in time = %d, want 200 and %s more", code, want)
				}
				token = next
			}
			now = now.Add(want + time.Minute)
			if code, _ := refresh(token); code != http.StatusUnauthorized {
				t.Fatalf("refresh after %s unused = %d, want 401", want, code)
			}

			now = start
			old := login()
			if _, err := raw.Exec(ctx, `UPDATE refresh_tokens SET expires_at=$2 WHERE token_hash=$1`, auth.HashSecret(old), start.Add(30*day)); err != nil {
				t.Fatal("age the sign-in")
			}
			now = start.Add(10 * day)
			if code, next := refresh(old); code != http.StatusOK || lasts(next) != want {
				t.Fatalf("refresh of an older sign-in = %d, want 200 and %s more", code, want)
			}
		})
	}
}
