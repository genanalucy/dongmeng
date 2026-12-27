package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

// AppleSignInParams carries a verified Apple identity into the store. Email is
// empty unless Apple marked it verified; Username and PasswordHash are only
// used when the identity is new and a fresh account must be created.
type AppleSignInParams struct {
	Subject      string
	Email        string
	Username     string
	PasswordHash string
	Now          time.Time
}

type AppleSignInResult struct {
	User    User
	Created bool
}

const appleEmailPrefix = "apple-"
const reservedEmailDomain = "@reserved.invalid"

// AppleReservedEmail is the placeholder login email for an Apple account that
// shared no email. It is derived from the subject so it is stable and unique,
// and it is never shown to clients.
func AppleReservedEmail(subject string) string {
	sum := sha256.Sum256([]byte(subject))
	return appleEmailPrefix + hex.EncodeToString(sum[:12]) + reservedEmailDomain
}

// IsReservedEmail reports placeholder addresses that must not reach clients.
func IsReservedEmail(email string) bool {
	if !strings.HasSuffix(email, reservedEmailDomain) {
		return false
	}
	return strings.HasPrefix(email, "phone-") || strings.HasPrefix(email, appleEmailPrefix)
}
