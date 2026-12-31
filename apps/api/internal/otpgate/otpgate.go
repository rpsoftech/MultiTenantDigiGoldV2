// Package otpgate decides whether a one time code entered by a person is accepted. It is pure: the caller loads
// the stored hash and attempt count, calls Check, then persists the outcome in the same transaction.
package otpgate

import (
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
)

// DefaultMaxAttempts is how many wrong codes a challenge tolerates before it is dead.
const DefaultMaxAttempts int16 = 5

// Verdict is the outcome of one check.
type Verdict int

const (
	// Accepted means the code matches and has not expired.
	Accepted Verdict = iota
	// Wrong means the code does not match. Count the attempt.
	Wrong
	// Expired means the lifetime of the code has run out.
	Expired
	// Locked means the code already used up its attempts.
	Locked
)

// Check compares entered with the stored hash. The hash is made with auth.HashOTP over the same tenant and scope.
// A wrong code that is the last allowed attempt is still Wrong: the caller sees attempts+1 >= max and kills it.
func Check(secret []byte, tenantID int64, scope, entered, storedHash string, attempts, maxAttempts int16, now, expiresAt time.Time) Verdict {
	if maxAttempts <= 0 {
		maxAttempts = DefaultMaxAttempts
	}
	switch {
	case attempts >= maxAttempts:
		return Locked
	case !now.Before(expiresAt):
		return Expired
	case !auth.EqualHash(storedHash, auth.HashOTP(secret, tenantID, scope, entered)):
		return Wrong
	}
	return Accepted
}

// Exhausted reports whether attempts, after one more wrong try, reaches the limit.
func Exhausted(attempts, maxAttempts int16) bool {
	if maxAttempts <= 0 {
		maxAttempts = DefaultMaxAttempts
	}
	return attempts+1 >= maxAttempts
}
