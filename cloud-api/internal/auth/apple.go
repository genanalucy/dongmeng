package auth

import (
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Sign in with Apple identity-token verification.
//
// The iOS client asks Apple for an identity token with request.nonce set to
// the lowercase hex SHA-256 of a random raw nonce, then sends the token and the
// raw nonce here. The token is an RS256 JWT signed by one of Apple's published
// keys; its audience is the app's bundle identifier.

const (
	AppleIssuer       = "https://appleid.apple.com"
	AppleKeysURL      = "https://appleid.apple.com/auth/keys"
	appleClockLeeway  = time.Minute
	appleKeysTTL      = time.Hour
	appleKeysMinFetch = time.Minute
	// appleKeysRetry is the pause after a failed fetch. applePatience is how
	// long a sign-in waits for a refresh when its key is already known.
	appleKeysRetry    = 5 * time.Second
	appleKeysTimeout  = 10 * time.Second
	applePatience     = 2 * time.Second
	appleKeysMaxBytes = 64 << 10
)

var (
	ErrAppleTokenInvalid = errors.New("invalid apple identity token")
	ErrAppleKeyNotFound  = errors.New("apple signing key not found")
	// ErrAppleUnavailable means that Apple could not be asked for its keys. It
	// says nothing about the token.
	ErrAppleUnavailable = errors.New("apple keys unavailable")
)

// AppleIdentity is the verified subset of an identity token. Subject is the
// stable, team-scoped Apple user identifier.
type AppleIdentity struct {
	Subject       string
	Email         string
	EmailVerified bool
	PrivateEmail  bool
}

// AppleKeySource resolves Apple's RSA signing keys by key ID.
type AppleKeySource interface {
	Key(ctx context.Context, kid string) (*rsa.PublicKey, error)
}

// AppleVerifier checks issuer, audience, expiry, signature and nonce.
type AppleVerifier struct {
	// Audiences are the accepted bundle identifiers (APPLE_SIGN_IN_AUDIENCES).
	Audiences []string
	Keys      AppleKeySource
	Now       func() time.Time
}

type appleClaims struct {
	jwt.RegisteredClaims
	Email          string    `json:"email"`
	EmailVerified  appleBool `json:"email_verified"`
	IsPrivateEmail appleBool `json:"is_private_email"`
	Nonce          string    `json:"nonce"`
}

// appleBool accepts both JSON booleans and the "true"/"false" strings Apple
// has historically sent for email_verified and is_private_email.
type appleBool bool

func (b *appleBool) UnmarshalJSON(data []byte) error {
	switch strings.Trim(string(data), `"`) {
	case "true":
		*b = true
	case "false", "", "null":
		*b = false
	default:
		return fmt.Errorf("invalid apple boolean %s", data)
	}
	return nil
}

// AppleNonceHash is what the client must pass to Apple as request.nonce.
func AppleNonceHash(rawNonce string) string {
	sum := sha256.Sum256([]byte(rawNonce))
	return hex.EncodeToString(sum[:])
}

func (v AppleVerifier) Verify(ctx context.Context, identityToken, rawNonce string) (AppleIdentity, error) {
	if len(v.Audiences) == 0 || v.Keys == nil || identityToken == "" || rawNonce == "" {
		return AppleIdentity{}, ErrAppleTokenInvalid
	}
	now := time.Now
	if v.Now != nil {
		now = v.Now
	}
	var claims appleClaims
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithIssuer(AppleIssuer),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(appleClockLeeway),
		jwt.WithTimeFunc(now),
	)
	_, err := parser.ParseWithClaims(identityToken, &claims, func(token *jwt.Token) (any, error) {
		kid, _ := token.Header["kid"].(string)
		if kid == "" {
			return nil, ErrAppleKeyNotFound
		}
		return v.Keys.Key(ctx, kid)
	})
	if errors.Is(err, ErrAppleUnavailable) {
		return AppleIdentity{}, err
	}
	if err != nil {
		return AppleIdentity{}, fmt.Errorf("%w: %v", ErrAppleTokenInvalid, err)
	}
	if !v.audienceAllowed(claims.Audience) {
		return AppleIdentity{}, fmt.Errorf("%w: audience", ErrAppleTokenInvalid)
	}
	subject := strings.TrimSpace(claims.Subject)
	if subject == "" || len(subject) > 255 {
		return AppleIdentity{}, fmt.Errorf("%w: subject", ErrAppleTokenInvalid)
	}
	expected := AppleNonceHash(rawNonce)
	if claims.Nonce == "" || subtle.ConstantTimeCompare([]byte(strings.ToLower(claims.Nonce)), []byte(expected)) != 1 {
		return AppleIdentity{}, fmt.Errorf("%w: nonce", ErrAppleTokenInvalid)
	}
	return AppleIdentity{
		Subject:       subject,
		Email:         strings.ToLower(strings.TrimSpace(claims.Email)),
		EmailVerified: bool(claims.EmailVerified),
		PrivateEmail:  bool(claims.IsPrivateEmail),
	}, nil
}

func (v AppleVerifier) audienceAllowed(audience jwt.ClaimStrings) bool {
	for _, got := range audience {
		for _, want := range v.Audiences {
			if got == want {
				return true
			}
		}
	}
	return false
}

// AppleJWKS fetches and caches Apple's published keys. An unknown key ID
// triggers at most one refetch per minute, so key rotation is picked up
// without letting forged kids hammer Apple. Only one fetch runs at a time and
// everybody who needs it shares it.
type AppleJWKS struct {
	URL      string
	Client   *http.Client
	Now      func() time.Time
	Patience time.Duration // 0 means applePatience

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
	failedAt  time.Time
	failure   error
	fetching  chan struct{} // closed when the running fetch is over
}

func NewAppleJWKS(client *http.Client) *AppleJWKS {
	if client == nil {
		client = &http.Client{Timeout: appleKeysTimeout}
	}
	return &AppleJWKS{URL: AppleKeysURL, Client: client}
}

func (s *AppleJWKS) Key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	key, done, err := s.lookup(kid)
	if done == nil {
		return key, err
	}
	// Serve a stale but known key rather than keeping every login waiting
	// while Apple's endpoint is briefly unavailable.
	var enough <-chan time.Time
	if key != nil {
		patience := s.Patience
		if patience == 0 {
			patience = applePatience
		}
		timer := time.NewTimer(patience)
		defer timer.Stop()
		enough = timer.C
	}
	select {
	case <-done:
		return s.known(kid)
	case <-enough:
		return key, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// lookup answers from the cache. When the cache is not enough, done is closed
// once the fetch it started or joined is over; key is then the stale key, if any.
func (s *AppleJWKS) lookup(kid string) (key *rsa.PublicKey, done <-chan struct{}, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	key = s.keys[kid]
	fresh := s.keys != nil && now.Sub(s.fetchedAt) < appleKeysTTL
	if key != nil && fresh {
		return key, nil, nil
	}
	if s.fetching == nil {
		if fresh && now.Sub(s.fetchedAt) < appleKeysMinFetch {
			return nil, nil, ErrAppleKeyNotFound
		}
		if s.failure != nil && now.Sub(s.failedAt) < appleKeysRetry {
			if key != nil {
				return key, nil, nil
			}
			return nil, nil, s.failure
		}
		s.fetching = make(chan struct{})
		go s.refresh(s.fetching)
	}
	return key, s.fetching, nil
}

func (s *AppleJWKS) known(kid string) (*rsa.PublicKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if key, ok := s.keys[kid]; ok {
		return key, nil
	}
	if s.failure != nil {
		return nil, s.failure
	}
	return nil, ErrAppleKeyNotFound
}

// refresh belongs to nobody's request: whoever started it may hang up.
func (s *AppleJWKS) refresh(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), appleKeysTimeout)
	defer cancel()
	keys, err := s.fetch(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.failure, s.failedAt = fmt.Errorf("%w: %w", ErrAppleUnavailable, err), s.now()
	} else {
		s.keys, s.fetchedAt, s.failure = keys, s.now(), nil
	}
	s.fetching = nil
	close(done)
}

func (s *AppleJWKS) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *AppleJWKS) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	url := s.URL
	if url == "" {
		url = AppleKeysURL
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	response, err := s.Client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("fetch apple keys: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch apple keys: status %d", response.StatusCode)
	}
	return ParseAppleJWKS(io.LimitReader(response.Body, appleKeysMaxBytes))
}

// ParseAppleJWKS reads a JWKS document and keeps only usable RSA keys.
func ParseAppleJWKS(r io.Reader) (map[string]*rsa.PublicKey, error) {
	var document struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(r).Decode(&document); err != nil {
		return nil, fmt.Errorf("decode apple keys: %w", err)
	}
	keys := make(map[string]*rsa.PublicKey)
	for _, item := range document.Keys {
		if item.Kty != "RSA" || item.Kid == "" {
			continue
		}
		n, errN := base64.RawURLEncoding.DecodeString(item.N)
		e, errE := base64.RawURLEncoding.DecodeString(item.E)
		if errN != nil || errE != nil || len(n) < 256 || len(e) == 0 || len(e) > 4 {
			continue
		}
		exponent := 0
		for _, b := range e {
			exponent = exponent<<8 | int(b)
		}
		keys[item.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: exponent}
	}
	if len(keys) == 0 {
		return nil, errors.New("apple keys document has no usable RSA keys")
	}
	return keys, nil
}

// StaticAppleKeys serves fixed keys (tests and local development).
type StaticAppleKeys map[string]*rsa.PublicKey

func (s StaticAppleKeys) Key(_ context.Context, kid string) (*rsa.PublicKey, error) {
	if key, ok := s[kid]; ok {
		return key, nil
	}
	return nil, ErrAppleKeyNotFound
}
