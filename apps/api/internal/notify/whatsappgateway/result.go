package whatsappgateway

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// parseResult says whether the gateway sent the message to number (digits, as sent).
//
// ASSUMPTION: the gateway documents the result per number as true (sent) or false (not sent), but not the JSON
// shape of the answer. This function is the only place that knows the shape, so it is the one to change once the
// real answer is confirmed. Until then it accepts:
//
//	true                                       one recipient, bare boolean
//	{"919876543210": true}                     object keyed by number (a "+" or an "@..." suffix on the key is ignored)
//	{"919876543210": {"status": true}}         the value may be an object with status, sent, success or result
//	[{"number": "919876543210", "status": true}]   list of items (number, to or phone; status, sent, success or result)
//	[true]                                     list of booleans, in the order of the recipients
//	{"result": ..}                             one wrapper level named result, results, data or response
//
// A value counts as sent only when it is true, or one of the strings "true", "sent", "ok", "success". Anything
// else, including a shape not listed here or a missing number, is treated as not sent. The caller makes that a
// permanent failure, because a message that may have gone out must not be sent again blindly.
func parseResult(raw []byte, number string) (bool, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return false, errors.New("whatsappgateway: gateway answer is not json")
	}
	sent, ok := resultFor(v, number, 0)
	if !ok {
		return false, errors.New("whatsappgateway: gateway answer has an unknown shape, treated as not sent")
	}
	return sent, nil
}

var statusKeys = []string{"status", "sent", "success", "result"}
var wrapperKeys = []string{"result", "results", "data", "response"}

// resultFor finds the verdict for number in v. ok is false when the shape or the number is not recognised.
func resultFor(v any, number string, depth int) (sent, ok bool) {
	if s, isVerdict := verdict(v); isVerdict {
		return s, true
	}
	switch t := v.(type) {
	case []any:
		if len(t) == 1 {
			if s, ok := verdict(t[0]); ok {
				return s, true
			}
		}
		for _, item := range t {
			m, isMap := item.(map[string]any)
			if !isMap {
				continue
			}
			for _, nk := range []string{"number", "to", "phone"} {
				if n, has := m[nk]; has && sameNumber(n, number) {
					return itemVerdict(m)
				}
			}
		}
	case map[string]any:
		for k, val := range t {
			if sameNumber(k, number) {
				if s, ok := verdict(val); ok {
					return s, true
				}
				if m, isMap := val.(map[string]any); isMap {
					return itemVerdict(m)
				}
				return false, false
			}
		}
		if depth == 0 {
			for _, wk := range wrapperKeys {
				if inner, has := t[wk]; has {
					return resultFor(inner, number, depth+1)
				}
			}
		}
	}
	return false, false
}

func itemVerdict(m map[string]any) (sent, ok bool) {
	for _, k := range statusKeys {
		if val, has := m[k]; has {
			return verdict(val)
		}
	}
	return false, false
}

// verdict reads a single true or false value.
func verdict(v any) (sent, ok bool) {
	switch t := v.(type) {
	case bool:
		return t, true
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "true", "sent", "ok", "success":
			return true, true
		case "false", "failed", "error":
			return false, true
		}
	}
	return false, false
}

// sameNumber compares a number from the answer with ours, by digits only, so "+91...", "91...@c.us" and a list
// entry typed as a JSON number all match.
func sameNumber(v any, number string) bool {
	var s string
	switch t := v.(type) {
	case string:
		s = t
	case float64:
		s = formatFloat(t)
	default:
		return false
	}
	if i := strings.IndexByte(s, '@'); i >= 0 {
		s = s[:i]
	}
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String() == number
}

func formatFloat(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }
