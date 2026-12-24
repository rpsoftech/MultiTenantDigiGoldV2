package telemetry

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"regexp"
	"strings"
)

// collectorStatus finds the status code in the exporter's "failed to send ... to <url>: 403 Forbidden" message.
var collectorStatus = regexp.MustCompile(`failed to send (?:metrics )?to \S+: ([1-5][0-9][0-9]) `)

// cause says why an export failed, in words that are safe to log. The exporter's own message holds the collector's
// address, whose path can carry a token, and the collector's answer, so it is never logged itself.
func cause(err error) string {
	var op *net.OpError
	var cert *tls.CertificateVerificationError
	switch msg := err.Error(); {
	case errors.As(err, &op):
		return "network: " + op.Error()
	case errors.As(err, &cert):
		return cert.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case collectorStatus.MatchString(msg):
		return "collector answered " + collectorStatus.FindStringSubmatch(msg)[1]
	case strings.Contains(msg, "partial success"):
		return "collector rejected part of the data"
	case strings.Contains(msg, "retry-able request failure: body: "):
		return "collector answered 429, 502, 503 or 504"
	default:
		return "unknown (the exporter's message is withheld: it can hold the collector address)"
	}
}
