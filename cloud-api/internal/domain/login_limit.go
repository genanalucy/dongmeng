package domain

import (
	"context"
	"time"
)

// Wrong passwords allowed in one hour. The first limit stops guessing one
// account; the second one network trying many accounts; the third many
// networks trying one account. The last two are high on purpose: an office
// shares one address, and a stranger should not easily lock somebody out.
const (
	LoginFailuresPerAccountAndIP = 10
	LoginFailuresPerIP           = 100
	LoginFailuresPerAccount      = 100
)

// LoginAttempt names the buckets one password attempt counts against, as keyed
// hashes. An empty IP leaves the per-network limit out.
type LoginAttempt struct {
	AccountAndIP []byte
	Account      []byte
	IP           []byte
}

type LoginLimitStore interface {
	// ReserveLoginAttempt counts an attempt before the password is checked, so
	// parallel guesses cannot slip past the limit. Over a limit it returns a
	// RateLimitedError and counts nothing.
	ReserveLoginAttempt(context.Context, LoginAttempt, time.Time) error
	// ReleaseLoginAttempt takes a counted attempt back once the password was
	// right, and forgets this network's earlier mistakes on the account.
	ReleaseLoginAttempt(context.Context, LoginAttempt) error
}
