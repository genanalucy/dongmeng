package auth

import (
	"context"
	"runtime"
	"sync"
)

// One password check takes 64 MiB, so a burst of sign-ins could exhaust the
// server's memory. Further checks wait for their turn.
var loginChecks = make(chan struct{}, max(2, min(4, runtime.NumCPU())))

// absentPasswordHash is checked when there is no usable password, so that the
// answer takes as long as for a real account.
var absentPasswordHash = sync.OnceValues(func() (string, error) { return HashPassword("Absent-account-1") })

// VerifyLoginPassword is VerifyPassword for the public sign-in route. An empty
// or unusable hash is never accepted. The error is ctx's when it ended first.
func VerifyLoginPassword(ctx context.Context, encoded, password string) (bool, error) {
	select {
	case loginChecks <- struct{}{}:
		defer func() { <-loginChecks }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	if _, _, _, _, _, err := decodePasswordHash(encoded); err != nil {
		absent, err := absentPasswordHash()
		if err != nil {
			return false, err
		}
		_, _ = VerifyPassword(absent, password)
		return false, nil
	}
	valid, err := VerifyPassword(encoded, password)
	return valid && err == nil, nil
}
