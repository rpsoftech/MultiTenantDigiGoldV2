package whatsappgateway

import (
	"bytes"
	"encoding/json"
	"errors"
)

// parseResult says whether the gateway sent the message to number (digits, as sent).
//
// The answer shape is confirmed by the gateway's maintainer: one flat JSON object keyed by phone number, each
// value a boolean (true: sent, false: not sent), for example {"919420000001": true, "912340000002": false}.
//
// Anything else fails closed, so a message that may have gone out is never retried blindly: a body that is not
// json, an empty object, an object without our number, a value that is not a boolean, a bare boolean, a list.
// The caller turns the error into a permanent failure.
func parseResult(raw []byte, number string) (bool, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return false, errors.New("whatsappgateway: gateway answer is not a json object")
	}
	v, ok := m[number]
	if !ok {
		return false, errors.New("whatsappgateway: gateway answer has no result for the number, treated as not sent")
	}
	switch string(bytes.TrimSpace(v)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, errors.New("whatsappgateway: gateway result is not a boolean, treated as not sent")
}
