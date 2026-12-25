package pageconfig

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"strings"
)

//go:embed default.json
var defaultJSON []byte

// DefaultConfig is what a tenant that has saved nothing is served: the standard home and customer pages under the
// tenant's own name. packages/config-schema tests the same file.
func DefaultConfig(brandName string) json.RawMessage {
	if strings.TrimSpace(brandName) == "" {
		brandName = "Jewellers"
	}
	quoted, _ := json.Marshal(brandName) // a string always marshals
	return bytes.ReplaceAll(defaultJSON, []byte(`"{{brandName}}"`), quoted)
}
