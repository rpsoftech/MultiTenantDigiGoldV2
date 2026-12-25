package tenantconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestKindMessagingIsTheOnlyFallbackKind(t *testing.T) {
	want := map[Kind]bool{KindWhatsApp: true, KindSMS: true, KindEmail: true, KindPayment: false, KindERP: false, KindVendor: false}
	if len(want) != len(Kinds) {
		t.Fatal("a kind was added: decide whether it falls back and list it here")
	}
	for k, w := range want {
		if k.Messaging() != w {
			t.Errorf("%s.Messaging() = %v, want %v", k, k.Messaging(), w)
		}
		if !k.Valid() {
			t.Errorf("%s is not valid", k)
		}
	}
	if Kind("telegram").Valid() {
		t.Error("unknown kind is valid")
	}
}

func TestValidate(t *testing.T) {
	good := Creds{"phone_number_id": "1", "access_token": "EAAG-token-with-length", "app_secret": "s"}
	hint, err := Validate(KindWhatsApp, "whatsapp_cloud", good)
	if err != nil || hint != "****ngth" {
		t.Fatalf("good: %q %v", hint, err)
	}
	if h, _ := Validate(KindWhatsApp, "whatsapp_gateway", Creds{"base_url": "https://gw.example.com", "token": "short"}); h != "****" {
		t.Errorf("a short value must not reveal its end: %q", h)
	}
	bad := map[string]struct {
		kind Kind
		prov string
		c    Creds
		want error
	}{
		"bad kind":       {"nope", "x", good, ErrBadKind},
		"bad provider":   {KindWhatsApp, "nope", good, ErrBadProvider},
		"wrong kind":     {KindPayment, "whatsapp_cloud", good, ErrBadProvider},
		"sms has none":   {KindSMS, "anything", Creds{}, ErrBadProvider},
		"missing":        {KindWhatsApp, "whatsapp_cloud", Creds{"access_token": "SECRETVALUE-1234"}, ErrBadField},
		"blank required": {KindWhatsApp, "whatsapp_cloud", Creds{"phone_number_id": " ", "access_token": "a", "app_secret": "b"}, ErrBadField},
		"extra":          {KindWhatsApp, "whatsapp_cloud", Creds{"phone_number_id": "1", "access_token": "a", "app_secret": "b", "x": "SECRETVALUE-1234"}, ErrBadField},
		"too long":       {KindWhatsApp, "whatsapp_cloud", Creds{"phone_number_id": "1", "access_token": strings.Repeat("a", 5000), "app_secret": "b"}, ErrBadField},
	}
	for name, c := range bad {
		_, err := Validate(c.kind, c.prov, c.c)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
			continue
		}
		if strings.Contains(err.Error(), "SECRETVALUE") {
			t.Errorf("%s: error echoes a value: %v", name, err)
		}
	}
}

func TestEveryKindWithProvidersHasRequiredFieldsAndAHintField(t *testing.T) {
	for k, ps := range schemas {
		for name, s := range ps {
			if len(s.Required) == 0 {
				t.Errorf("%s/%s has no required field", k, name)
			}
			all := append(append([]string{}, s.Required...), s.Optional...)
			found := false
			for _, f := range all {
				found = found || f == s.HintField
			}
			if !found {
				t.Errorf("%s/%s: hint field %q is not a field", k, name, s.HintField)
			}
		}
	}
}

func TestCredsNeverPrintOrEncode(t *testing.T) {
	c := Creds{"access_token": "TOPSECRET-VALUE"}
	var buf strings.Builder
	h := slog.NewJSONHandler(&buf, nil)
	slog.New(h).Info("x", "creds", c, "group", slog.GroupValue(slog.Any("c", c)))
	raw, _ := json.Marshal(map[string]any{"c": c, "r": Resolved{Creds: c}})
	outs := []string{
		fmt.Sprint(c), fmt.Sprintf("%v", c), fmt.Sprintf("%+v", c), fmt.Sprintf("%#v", c), fmt.Sprintf("%s", c),
		fmt.Sprintf("%v", Resolved{Creds: c}), fmt.Sprintf("%+v", Resolved{Creds: c}), fmt.Sprintf("%#v", Resolved{Creds: c}),
		buf.String(), string(raw), fmt.Sprint(fmt.Errorf("wrapped: %v", c)),
	}
	for i, o := range outs {
		if strings.Contains(o, "TOPSECRET") {
			t.Errorf("output %d leaks: %s", i, o)
		}
	}
	// Reading a field still works.
	if c["access_token"] != "TOPSECRET-VALUE" {
		t.Fatal("field read broken")
	}
}

func TestURLFieldsMustBePublicHTTPS(t *testing.T) {
	for _, u := range []string{"http://gw.example.com", "https://localhost", "https://localhost.", "https://db.internal.", "https://foo.local.", "https://LOCALHOST.", "https://127.0.0.1", "https://10.1.2.3/x", "https://192.168.0.5",
		"https://169.254.169.254/latest", "https://[::1]/", "https://intranet", "https://db.internal", "https://user:pw@gw.example.com",
		"ftp://gw.example.com", "gw.example.com", "https://0.0.0.0"} {
		if _, err := Validate(KindWhatsApp, "whatsapp_gateway", Creds{"base_url": u, "token": "t"}); !errors.Is(err, ErrBadField) {
			t.Errorf("%q accepted: %v", u, err)
		}
	}
	for _, u := range []string{"https://gw.example.com", "https://gw.example.com:8443/api", "https://8.8.8.8"} {
		if _, err := Validate(KindWhatsApp, "whatsapp_gateway", Creds{"base_url": u, "token": "t"}); err != nil {
			t.Errorf("%q refused: %v", u, err)
		}
	}
}
