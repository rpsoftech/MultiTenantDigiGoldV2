package tenantconfig

import (
	"encoding/json"
	"log/slog"
)

// Creds are decrypted credential fields. Every way of printing, logging or encoding them shows "[redacted]", so a
// value passed to a logger, an error or a JSON response by mistake leaks nothing. Read a field with c["name"].
type Creds map[string]string

const redacted = "[redacted]"

// String implements fmt.Stringer.
func (Creds) String() string { return redacted }

// GoString implements fmt.GoStringer (the %#v verb).
func (Creds) GoString() string { return redacted }

// LogValue implements slog.LogValuer.
func (Creds) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON refuses to put credentials on the wire: it writes the redaction marker.
func (Creds) MarshalJSON() ([]byte, error) { return json.Marshal(redacted) }
