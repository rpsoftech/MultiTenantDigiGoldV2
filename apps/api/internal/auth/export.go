package auth

// Small exported wrappers so other packages can issue and check one time codes the same way sign in does.

// NewOTP returns a uniformly random six digit code.
func NewOTP() (string, error) { return newOTP() }

// HashOTP binds a code to a tenant and a scope with the server secret. For sign in the scope is the phone number.
// Other flows pass a scope that can never be a phone number, so a hash made for one flow is useless in another.
func HashOTP(secret []byte, tenantID int64, scope, otp string) string {
	return otpHash(secret, tenantID, scope, otp)
}

// EqualHash compares two hashes in constant time.
func EqualHash(a, b string) bool { return equalHash(a, b) }
