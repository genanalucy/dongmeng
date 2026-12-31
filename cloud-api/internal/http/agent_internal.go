package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dngmeng/cloud-api/internal/auth"
	"github.com/dngmeng/cloud-api/internal/domain"
	"github.com/google/uuid"
)

// AgentInternalAuthorizePath is the internal, service-to-service endpoint the
// Agent calls to authorize a presented translation-session JWT against the
// persisted session lifecycle. It intentionally lives outside the public
// /api/v1 group: it must never be routed by the public reverse proxy, and it
// is mounted only when the deployment configures a shared service token.
const AgentInternalAuthorizePath = "/internal/v1/agent/translation-sessions/authorize"

// maxAgentTokenBytes bounds the submitted translation-session JWT; issued
// tokens are far smaller, so anything beyond this is malformed input.
const maxAgentTokenBytes = 4096

// agentSessionAuthorizer is the persisted-lifecycle authorization the internal
// boundary reuses. It is the same facade the public session endpoints use.
type agentSessionAuthorizer interface {
	AuthorizeTranslationSession(ctx context.Context, token string, now time.Time) (auth.Claims, error)
	RecordSessionAudio(ctx context.Context, token string, connection uuid.UUID, seconds int, now time.Time) error
	CheckRunningQuota(ctx context.Context, claims auth.Claims, now time.Time) error
}

// The Agent reports the speech seconds of one connection in headers, not in
// the body: a Cloud or Agent that predates them simply ignores them, so the
// two can be deployed in either order.
const (
	agentConnectionHeader   = "X-LiveTrans-Connection-ID"
	agentAudioSecondsHeader = "X-LiveTrans-Audio-Seconds"
	// maxReportedAudioSeconds is far above what one connection can stream;
	// anything larger is a malformed report.
	maxReportedAudioSeconds = 86400
)

func reportedAudio(r *http.Request) (uuid.UUID, int, bool) {
	connection, err := uuid.Parse(r.Header.Get(agentConnectionHeader))
	if err != nil || connection == uuid.Nil {
		return uuid.Nil, 0, false
	}
	seconds, err := strconv.Atoi(r.Header.Get(agentAudioSecondsHeader))
	if err != nil || seconds < 1 || seconds > maxReportedAudioSeconds {
		return uuid.Nil, 0, false
	}
	return connection, seconds, true
}

// nothingNewToCount reports whether the Agent named its connection without a
// total: nothing was used since its last report, so the allowance needs no
// new look. A first check and an older Agent never do this.
func nothingNewToCount(r *http.Request) bool {
	connection, err := uuid.Parse(r.Header.Get(agentConnectionHeader))
	return err == nil && connection != uuid.Nil && r.Header.Get(agentAudioSecondsHeader) == ""
}

type agentAuthorizeRequest struct {
	// Token is the compact translation-session JWT exactly as the Agent
	// received it from its client. No caller-supplied user, session, or
	// install identifiers are trusted: identity comes only from the verified
	// token claims and the persisted session record.
	Token string `json:"token"`
}

type agentAuthorizeResponse struct {
	Active bool   `json:"active"`
	Reason string `json:"reason,omitempty"`
}

func (a api) warnQuota(r *http.Request, stage string) {
	if a.logger != nil {
		a.logger.Warn("usage allowance step failed", "request_id", RequestIDFromContext(r.Context()), "stage", stage)
	}
}

// agentServiceAuth rejects every request that does not present the exact
// shared Agent service token in a Bearer authorization header. Comparison is
// constant-time over SHA-256 digests so neither length nor prefix leaks.
func (a api) agentServiceAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		expected := sha256.Sum256([]byte(a.agentServiceToken))
		raw, ok := bearer(r.Header.Values("Authorization"))
		if ok {
			presented := sha256.Sum256([]byte(raw))
			if subtle.ConstantTimeCompare(expected[:], presented[:]) == 1 {
				next.ServeHTTP(w, r)
				return
			}
		}
		unauthorized(w, r)
	})
}

// agentSessionAuthorize answers whether the translation-session JWT the Agent
// holds is still authorized by the persisted lifecycle. The Agent is the only
// intended caller; the response vocabulary is deliberately tiny:
//
//   - 200 {"active":true}                       session may run
//   - 200 {"active":false,"reason":<safe>}      identity-matched terminal state
//   - 200 {"active":false}                      definitive denial without reason
//   - 400 invalid_request                       malformed request body
//
// Unknown, unparseable, or store-failed tokens never carry a reason, so the
// endpoint leaks no lifecycle detail to probing. Store failures collapse to a
// generic inactive answer: authorization fails closed.
func (a api) agentSessionAuthorize(w http.ResponseWriter, r *http.Request) {
	var request agentAuthorizeRequest
	if err := decode(w, r, &request); err != nil {
		writeError(w, r, http.StatusBadRequest, "invalid_request")
		return
	}
	request.Token = strings.TrimSpace(request.Token)
	if request.Token == "" || len(request.Token) > maxAgentTokenBytes {
		writeError(w, r, http.StatusBadRequest, "invalid_request")
		return
	}
	// Record first: the last report of a turn may arrive after the client
	// already ended the session, and it still counts. Metering problems never
	// interrupt a translation.
	connection, seconds, reported := reportedAudio(r)
	if reported {
		if err := a.sessionAuthorizer.RecordSessionAudio(r.Context(), request.Token, connection, seconds, a.now()); err != nil && !errors.Is(err, domain.ErrUnauthorized) {
			a.warnQuota(r, "record session audio")
		}
	}
	claims, err := a.sessionAuthorizer.AuthorizeTranslationSession(r.Context(), request.Token, a.now())
	if err == nil && !nothingNewToCount(r) {
		quotaErr := a.sessionAuthorizer.CheckRunningQuota(r.Context(), claims, a.now())
		if errors.Is(quotaErr, domain.ErrQuotaExhausted) {
			writeJSON(w, http.StatusOK, agentAuthorizeResponse{Active: false, Reason: string(domain.TerminationQuotaExhausted)})
			return
		}
		if quotaErr != nil {
			a.warnQuota(r, "check running allowance")
		}
	}
	if err == nil {
		writeJSON(w, http.StatusOK, agentAuthorizeResponse{Active: true})
		return
	}
	if errors.Is(err, domain.ErrStoreUnavailable) {
		// Non-200 makes the Agent treat Cloud as unreachable (bounded
		// tolerance, then fail closed) rather than as a final denial.
		w.Header().Set("Retry-After", "1")
		writeError(w, r, http.StatusServiceUnavailable, "unavailable")
		return
	}
	var terminated domain.TerminatedTranslationSessionError
	if errors.As(err, &terminated) && domain.SafeTranslationTerminationReason(terminated.Reason) {
		writeJSON(w, http.StatusOK, agentAuthorizeResponse{Active: false, Reason: string(terminated.Reason)})
		return
	}
	writeJSON(w, http.StatusOK, agentAuthorizeResponse{Active: false})
}
