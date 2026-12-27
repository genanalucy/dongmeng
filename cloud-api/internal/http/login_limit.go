package httpapi

import (
	"net/http"
	"net/netip"

	"github.com/dngmeng/cloud-api/internal/domain"
)

// loginAttempt names the buckets a password attempt counts against. account is
// the user's id, so an account's email, phone and username share one count, or
// the typed identifier when nobody has it.
func (a api) loginAttempt(r *http.Request, account string) domain.LoginAttempt {
	key := func(value string) []byte {
		return registrationRateLimitKey(a.loginLimitKey, "login:"+value)
	}
	network := "unknown"
	ip := trustedClientIP(r)
	if ip.IsValid() {
		network = ip.String()
		// One home or phone gets a whole /64 of IPv6 addresses.
		if ip.Is6() {
			if prefix, err := ip.Prefix(64); err == nil {
				network = prefix.String()
			}
		}
	}
	attempt := domain.LoginAttempt{AccountAndIP: key("account-ip:" + account + "\x00" + network), Account: key("account:" + account)}
	// Loopback means the proxy did not name the client. Counting it would put
	// every user in one bucket.
	if ip != (netip.Addr{}) && !ip.IsLoopback() {
		attempt.IP = key("ip:" + network)
	}
	return attempt
}

// releaseLoginAttempt takes the attempt back after a right password. Failing
// is not fatal: it then counts as a wrong one until the hour is over.
func (a api) releaseLoginAttempt(r *http.Request, attempt domain.LoginAttempt) {
	if err := a.store.ReleaseLoginAttempt(r.Context(), attempt); err != nil && a.logger != nil {
		a.logger.Warn("login attempt was not released", "request_id", RequestIDFromContext(r.Context()))
	}
}
