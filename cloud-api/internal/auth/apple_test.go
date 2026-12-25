package auth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var appleTestNow = time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)

func appleTestKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func signAppleToken(t *testing.T, key *rsa.PrivateKey, kid string, claims jwt.MapClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = kid
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func validAppleClaims(nonce string) jwt.MapClaims {
	return jwt.MapClaims{
		"iss":              AppleIssuer,
		"aud":              "com.livetrans.ios",
		"sub":              "001234.abcdef.0987",
		"iat":              appleTestNow.Add(-time.Minute).Unix(),
		"exp":              appleTestNow.Add(9 * time.Minute).Unix(),
		"email":            "Someone@PrivateRelay.AppleID.com",
		"email_verified":   "true",
		"is_private_email": true,
		"nonce":            AppleNonceHash(nonce),
	}
}

func testAppleVerifier(key *rsa.PrivateKey) AppleVerifier {
	return AppleVerifier{
		Audiences: []string{"com.livetrans.ios"},
		Keys:      StaticAppleKeys{"kid-1": &key.PublicKey},
		Now:       func() time.Time { return appleTestNow },
	}
}

func TestAppleVerifierAcceptsValidToken(t *testing.T) {
	key := appleTestKey(t)
	token := signAppleToken(t, key, "kid-1", validAppleClaims("raw-nonce"))
	identity, err := testAppleVerifier(key).Verify(context.Background(), token, "raw-nonce")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	want := AppleIdentity{Subject: "001234.abcdef.0987", Email: "someone@privaterelay.appleid.com", EmailVerified: true, PrivateEmail: true}
	if identity != want {
		t.Fatalf("identity = %+v, want %+v", identity, want)
	}
}

func TestAppleVerifierAcceptsBooleanClaimsAndMissingEmail(t *testing.T) {
	key := appleTestKey(t)
	claims := validAppleClaims("n")
	delete(claims, "email")
	claims["email_verified"] = false
	delete(claims, "is_private_email")
	identity, err := testAppleVerifier(key).Verify(context.Background(), signAppleToken(t, key, "kid-1", claims), "n")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if identity.Email != "" || identity.EmailVerified || identity.PrivateEmail {
		t.Fatalf("identity = %+v", identity)
	}
}

func TestAppleVerifierRejectsTamperedTokens(t *testing.T) {
	key := appleTestKey(t)
	other := appleTestKey(t)
	cases := map[string]func() (string, string){
		"wrong audience": func() (string, string) {
			c := validAppleClaims("n")
			c["aud"] = "com.someone.else"
			return signAppleToken(t, key, "kid-1", c), "n"
		},
		"wrong issuer": func() (string, string) {
			c := validAppleClaims("n")
			c["iss"] = "https://evil.example"
			return signAppleToken(t, key, "kid-1", c), "n"
		},
		"expired": func() (string, string) {
			c := validAppleClaims("n")
			c["exp"] = appleTestNow.Add(-2 * time.Minute).Unix()
			return signAppleToken(t, key, "kid-1", c), "n"
		},
		"missing expiry": func() (string, string) {
			c := validAppleClaims("n")
			delete(c, "exp")
			return signAppleToken(t, key, "kid-1", c), "n"
		},
		"issued in the future": func() (string, string) {
			c := validAppleClaims("n")
			c["iat"] = appleTestNow.Add(10 * time.Minute).Unix()
			return signAppleToken(t, key, "kid-1", c), "n"
		},
		"nonce mismatch": func() (string, string) {
			return signAppleToken(t, key, "kid-1", validAppleClaims("n")), "different"
		},
		"missing nonce claim": func() (string, string) {
			c := validAppleClaims("n")
			delete(c, "nonce")
			return signAppleToken(t, key, "kid-1", c), "n"
		},
		"signed by another key": func() (string, string) {
			return signAppleToken(t, other, "kid-1", validAppleClaims("n")), "n"
		},
		"unknown kid": func() (string, string) {
			return signAppleToken(t, key, "kid-9", validAppleClaims("n")), "n"
		},
		"empty subject": func() (string, string) {
			c := validAppleClaims("n")
			c["sub"] = " "
			return signAppleToken(t, key, "kid-1", c), "n"
		},
		"hs256 with public key bytes": func() (string, string) {
			token := jwt.NewWithClaims(jwt.SigningMethodHS256, validAppleClaims("n"))
			token.Header["kid"] = "kid-1"
			signed, _ := token.SignedString(key.PublicKey.N.Bytes())
			return signed, "n"
		},
		"garbage": func() (string, string) { return "not.a.jwt", "n" },
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			token, nonce := build()
			_, err := testAppleVerifier(key).Verify(context.Background(), token, nonce)
			if !errors.Is(err, ErrAppleTokenInvalid) {
				t.Fatalf("err = %v, want ErrAppleTokenInvalid", err)
			}
		})
	}
}

func TestAppleVerifierFailsClosedWithoutConfiguration(t *testing.T) {
	key := appleTestKey(t)
	token := signAppleToken(t, key, "kid-1", validAppleClaims("n"))
	for _, v := range []AppleVerifier{{Keys: StaticAppleKeys{}}, {Audiences: []string{"com.livetrans.ios"}}} {
		if _, err := v.Verify(context.Background(), token, "n"); !errors.Is(err, ErrAppleTokenInvalid) {
			t.Fatalf("err = %v", err)
		}
	}
	if _, err := testAppleVerifier(key).Verify(context.Background(), token, ""); !errors.Is(err, ErrAppleTokenInvalid) {
		t.Fatalf("empty nonce err = %v", err)
	}
}

func jwksDocument(keys map[string]*rsa.PublicKey) string {
	var items []string
	for kid, key := range keys {
		n := base64.RawURLEncoding.EncodeToString(key.N.Bytes())
		e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())
		items = append(items, fmt.Sprintf(`{"kty":"RSA","kid":%q,"use":"sig","alg":"RS256","n":%q,"e":%q}`, kid, n, e))
	}
	return `{"keys":[` + strings.Join(items, ",") + `]}`
}

func TestAppleJWKSCachesAndRefetchesOnRotation(t *testing.T) {
	first, second := appleTestKey(t), appleTestKey(t)
	var served atomic.Value
	served.Store(jwksDocument(map[string]*rsa.PublicKey{"k1": &first.PublicKey}))
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(served.Load().(string)))
	}))
	defer server.Close()

	clock := appleTestNow
	source := &AppleJWKS{URL: server.URL, Client: server.Client(), Now: func() time.Time { return clock }}
	ctx := context.Background()

	if key, err := source.Key(ctx, "k1"); err != nil || key.N.Cmp(first.N) != 0 {
		t.Fatalf("first key: %v", err)
	}
	if _, err := source.Key(ctx, "k1"); err != nil || hits.Load() != 1 {
		t.Fatalf("cached lookup refetched: hits=%d err=%v", hits.Load(), err)
	}
	// Unknown kid inside the minimum refetch window does not hit Apple again.
	if _, err := source.Key(ctx, "k2"); !errors.Is(err, ErrAppleKeyNotFound) || hits.Load() != 1 {
		t.Fatalf("unknown kid: hits=%d err=%v", hits.Load(), err)
	}
	// After rotation and the refetch window, the new key is picked up.
	served.Store(jwksDocument(map[string]*rsa.PublicKey{"k2": &second.PublicKey}))
	clock = clock.Add(2 * time.Minute)
	if key, err := source.Key(ctx, "k2"); err != nil || key.N.Cmp(second.N) != 0 || hits.Load() != 2 {
		t.Fatalf("rotated key: hits=%d err=%v", hits.Load(), err)
	}
}

func TestParseAppleJWKSRejectsUnusableDocuments(t *testing.T) {
	for _, body := range []string{`{}`, `{"keys":[{"kty":"EC","kid":"x"}]}`, `{"keys":[{"kty":"RSA","kid":"x","n":"AQAB","e":"AQAB"}]}`, `not json`} {
		if _, err := ParseAppleJWKS(strings.NewReader(body)); err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
}
