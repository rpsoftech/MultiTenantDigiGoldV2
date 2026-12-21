package auth_test

import (
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
)

// RFC 6238 appendix B, SHA-1 secret, six digit tail of the published eight digit codes.
func TestTOTPCodeMatchesRFC6238(t *testing.T) {
	secret := []byte("12345678901234567890")
	for unix, want := range map[int64]string{
		59: "287082", 1111111109: "081804", 1111111111: "050471", 1234567890: "005924", 2000000000: "279037",
	} {
		if got := auth.TOTPCode(secret, time.Unix(unix, 0)); got != want {
			t.Errorf("t=%d: got %s want %s", unix, got, want)
		}
	}
}
