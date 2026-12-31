package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/dngmeng/cloud-api/internal/domain"
)

const (
	requestIDHeader = "X-Request-ID"
	maxVisitors     = 10_000
	visitorTTL      = 10 * time.Minute
)

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

type requestIDKey struct{}

// RequestIDFromContext returns the sanitized request identifier.
func RequestIDFromContext(ctx context.Context) string {
	value, _ := ctx.Value(requestIDKey{}).(string)
	return value
}

// RequestID accepts a safe caller identifier or creates a cryptographically
// random value. Invalid values are never copied into headers or logs.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := strings.TrimSpace(r.Header.Get(requestIDHeader))
		if !requestIDPattern.MatchString(requestID) {
			requestID = newRequestID()
		}
		w.Header().Set(requestIDHeader, requestID)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, requestID)))
	})
}

func newRequestID() string {
	var value [16]byte
	if _, err := rand.Read(value[:]); err == nil {
		return hex.EncodeToString(value[:])
	}
	return strconv.FormatInt(time.Now().UnixNano(), 36)
}

// Recoverer converts panics to a stable response without exposing internals.
func Recoverer(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if recovered := recover(); recovered != nil {
					// The value itself may quote user data, except when the
					// runtime made it ("index out of range ...").
					cause := fmt.Sprintf("%T", recovered)
					if failure, ok := recovered.(runtime.Error); ok {
						cause = failure.Error()
					}
					logger.Error("request panic recovered", "request_id", RequestIDFromContext(r.Context()), "route", routePattern(r), "cause", cause, "stack", string(debug.Stack()))
					writeError(w, r, http.StatusInternalServerError, "internal_error")
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
	code   string // the error the client was told
	reason string // more than it was told, for the log only
}

// loggedBy finds the writer of AccessLog behind w, or nil.
func loggedBy(w http.ResponseWriter) *statusWriter {
	for {
		switch current := w.(type) {
		case *statusWriter:
			return current
		case interface{ Unwrap() http.ResponseWriter }:
			w = current.Unwrap()
		default:
			return nil
		}
	}
}

// logReason notes why a request was refused when the answer does not say. It
// must be one of a few fixed words, never anything that the client sent.
func logReason(w http.ResponseWriter, reason string) {
	if writer := loggedBy(w); writer != nil {
		writer.reason = reason
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(value []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	count, err := w.ResponseWriter.Write(value)
	w.bytes += count
	return count, err
}

// AccessLog records only bounded metadata. It intentionally excludes raw
// paths, query strings, headers, cookies, bodies, credentials, and client IPs.
// Of the User-Agent only the app, its version and its system are kept.
func AccessLog(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			started := time.Now()
			writer := &statusWriter{ResponseWriter: w}
			next.ServeHTTP(writer, r)
			status := writer.status
			if status == 0 {
				status = http.StatusOK
			}
			route, level := routePattern(r), slog.LevelInfo
			if route == AgentInternalAuthorizePath && status == http.StatusOK {
				// The Agent asks once a second for every running translation.
				// Answered checks would bury everything else in the log.
				level = slog.LevelDebug
			}
			attrs := []any{
				"request_id", RequestIDFromContext(r.Context()),
				"method", r.Method,
				"route", route,
				"status", status,
				"response_bytes", writer.bytes,
				"duration_ms", time.Since(started).Milliseconds(),
			}
			client, version, system := clientInfo(r.UserAgent())
			for _, more := range [][2]string{{"code", writer.code}, {"reason", writer.reason}, {"client", client}, {"app_version", version}, {"os", system}} {
				if more[1] != "" {
					attrs = append(attrs, more[0], more[1])
				}
			}
			logger.Log(r.Context(), level, "http request", attrs...)
		})
	}
}

func routePattern(r *http.Request) string {
	if ctx := chi.RouteContext(r.Context()); ctx != nil {
		if pattern := ctx.RoutePattern(); pattern != "" {
			return pattern
		}
	}
	return "unmatched"
}

// CORS applies an exact-match origin allowlist and handles preflight locally.
func CORS(allowedOrigins []string) func(http.Handler) http.Handler {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	for _, origin := range allowedOrigins {
		allowed[origin] = struct{}{}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin == "" {
				next.ServeHTTP(w, r)
				return
			}
			addVary(w.Header(), "Origin")
			if _, ok := allowed[origin]; !ok {
				writeError(w, r, http.StatusForbidden, "origin_not_allowed")
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Request-ID")
			w.Header().Set("Access-Control-Expose-Headers", requestIDHeader)
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				addVary(w.Header(), "Access-Control-Request-Method")
				addVary(w.Header(), "Access-Control-Request-Headers")
				w.Header().Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func addVary(header http.Header, value string) {
	for _, item := range header.Values("Vary") {
		for _, existing := range strings.Split(item, ",") {
			if strings.EqualFold(strings.TrimSpace(existing), value) {
				return
			}
		}
	}
	header.Add("Vary", value)
}

type visitor struct {
	tokens   float64
	lastSeen time.Time
}

// accountPatience is how long a signed-in request may wait for its turn. A new
// phone pulls its history page by page, up to 100 pages in a row; on a fast
// network that is more than the rate, and a refusal would leave it with half
// of the history until the app syncs again.
const accountPatience = time.Second

// Limiter is a bounded, per-instance token bucket. Signed-in requests are
// counted per account, all others per client address: a class or a meeting
// shares one public address, and one person opening the app sends about ten
// requests. A signed-in request beyond the rate waits up to accountPatience
// before it is refused; one without an account is refused at once.
type Limiter struct {
	// Account returns who a request belongs to, or "" when it does not carry a
	// valid access token. Nil counts everything by address.
	Account func(*http.Request) string

	mu        sync.Mutex
	visitors  map[string]*visitor
	rate      float64
	burst     float64
	now       func() time.Time
	lastSweep time.Time
}

// NewLimiter creates an in-memory limiter.
func NewLimiter(rate float64, burst int) *Limiter {
	return &Limiter{visitors: make(map[string]*visitor), rate: rate, burst: float64(burst), now: time.Now}
}

// Middleware rejects exhausted clients with 429. Health probes and CORS
// preflights are excluded to keep infrastructure checks deterministic. The
// /internal/ service boundary is excluded too: it is authenticated by its own
// constant-time shared service token, and rate limiting it by direct peer
// would collapse every Agent's per-session authorization polls into one
// public bucket.
func (l *Limiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions || r.URL.Path == "/healthz" || r.URL.Path == "/readyz" || strings.HasPrefix(r.URL.Path, "/internal/") {
			next.ServeHTTP(w, r)
			return
		}
		key, patience := l.key(r)
		wait, ok := l.take(key, patience)
		if !ok {
			w.Header().Set("Retry-After", "1")
			writeError(w, r, http.StatusTooManyRequests, "rate_limited")
			return
		}
		if wait > 0 {
			turn := time.NewTimer(wait)
			defer turn.Stop()
			select {
			case <-turn.C:
			case <-r.Context().Done():
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// key says whom a request counts for and how long it may wait for its turn.
func (l *Limiter) key(r *http.Request) (string, time.Duration) {
	if l.Account != nil {
		if account := l.Account(r); account != "" {
			return "account:" + account, accountPatience
		}
	}
	return limiterKey(r), 0
}

// limiterKey buckets by the real client. Behind the local reverse proxy every
// request arrives from loopback, so keying on RemoteAddr alone put all users
// in one shared bucket; trustedClientIP only honours a single
// X-Forwarded-For value when the direct peer is loopback.
func limiterKey(r *http.Request) string {
	return domain.ClientNetwork(trustedClientIP(r))
}

func clientIP(remoteAddress string) string {
	host, _, err := net.SplitHostPort(remoteAddress)
	if err != nil || net.ParseIP(host) == nil {
		return "unknown"
	}
	return host
}

func (l *Limiter) allow(key string) bool {
	_, ok := l.take(key, 0)
	return ok
}

// take books one request of key and says how long it has to wait for its turn.
// It books nothing when that would be longer than patience.
func (l *Limiter) take(key string, patience time.Duration) (time.Duration, bool) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	current, ok := l.visitors[key]
	if !ok {
		if !l.makeRoom(now) {
			return 0, false
		}
		l.visitors[key] = &visitor{tokens: l.burst - 1, lastSeen: now}
		return 0, true
	}
	elapsed := now.Sub(current.lastSeen).Seconds()
	current.tokens = min(l.burst, current.tokens+elapsed*l.rate)
	current.lastSeen = now
	if current.tokens < 1 {
		// Compared as seconds: at a very low rate a Duration would overflow.
		short := (1 - current.tokens) / l.rate
		if short > patience.Seconds() {
			return 0, false
		}
		current.tokens--
		return time.Duration(short * float64(time.Second)), true
	}
	current.tokens--
	return 0, true
}

func (l *Limiter) makeRoom(now time.Time) bool {
	if len(l.visitors) < maxVisitors {
		return true
	}
	// Sweep at most once a second under high-cardinality traffic. Unknown
	// peers are rejected while the bounded table is full instead of forcing an
	// O(n) scan for every request. Whoever has the full allowance again can be
	// forgotten without any difference to them; that takes seconds, so the
	// table only stays full when thousands really are active at once.
	if !l.lastSweep.IsZero() && now.Sub(l.lastSweep) < time.Second {
		return false
	}
	l.lastSweep = now
	cutoff := now.Add(-visitorTTL)
	for key, current := range l.visitors {
		if current.lastSeen.Before(cutoff) || current.tokens+now.Sub(current.lastSeen).Seconds()*l.rate >= l.burst {
			delete(l.visitors, key)
		}
	}
	return len(l.visitors) < maxVisitors
}
