package vendorbuy

import "errors"

// Why the last try did not buy, as staff may read it. The words are stored with the order and are part of the
// contract (api/openapi.yaml). The full cause stays in last_error and the log, never in an answer.
const (
	codeRefused           = "vendor_refused"
	codePlatformNotSet    = "platform_not_set"
	codeNoCredential      = "no_credential"
	codeCredentialRefused = "credential_refused"
	codeNoRate            = "no_rate"
	codeUnreachable       = "vendor_unreachable"
	codeVendorError       = "vendor_error"
)

var (
	errPlatformNotSet    = errors.New("vendorbuy: the vendor platform is not set up on this server")
	errNoCredential      = errors.New("vendorbuy: no usable vendor credential")
	errCredentialRefused = errors.New("vendorbuy: the vendor did not accept the shop")
	errNoRate            = errors.New("vendorbuy: the vendor has no usable rate or is not available")
	errUnreachable       = errors.New("vendorbuy: the vendor did not answer")
)

// errorCode names a failed try. Anything not known is the vendor's error.
func errorCode(err error) string {
	for _, x := range []struct {
		err  error
		code string
	}{
		{errRejected, codeRefused}, {errPlatformNotSet, codePlatformNotSet}, {errNoCredential, codeNoCredential},
		{errCredentialRefused, codeCredentialRefused}, {errNoRate, codeNoRate}, {errUnreachable, codeUnreachable},
	} {
		if errors.Is(err, x.err) {
			return x.code
		}
	}
	return codeVendorError
}
