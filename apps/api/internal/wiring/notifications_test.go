package wiring

import (
	"io"
	"log/slog"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

var quietLog = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestNewNotifyPartsPicksProvidersByName(t *testing.T) {
	cfg := config.Config{Notify: config.Notify{
		WhatsAppProvider: "whatsapp_cloud", EmailProvider: "smtp",
		WhatsAppCloudPhoneNumberID: "1", WhatsAppCloudAccessToken: "t", WhatsAppCloudAppSecret: "s",
		SMTPHost: "smtp.example.com", SMTPFrom: "a@example.com",
	}}
	np, err := newNotifyParts(cfg, quietLog)
	if err != nil {
		t.Fatal(err)
	}
	if np.WhatsApp == nil || np.WhatsApp.Name() != "whatsapp_cloud" || np.Email == nil || np.Email.Name() != "smtp" || len(np.InUse) != 2 {
		t.Fatalf("%+v", np)
	}
	for _, name := range []string{"whatsapp_cloud", "smtp", "log_whatsapp", "log_email"} {
		if _, err := np.Registry.Get(name); err != nil {
			t.Errorf("%s not registered: %v", name, err)
		}
	}
}

func TestNewNotifyPartsRefusesWhatIsWrong(t *testing.T) {
	cases := map[string]config.Config{
		"unknown whatsapp provider":  {Notify: config.Notify{WhatsAppProvider: "carrier_pigeon"}},
		"email provider on whatsapp": {Notify: config.Notify{WhatsAppProvider: "smtp", SMTPHost: "h", SMTPFrom: "a@b.com"}},
		"whatsapp provider on email": {Notify: config.Notify{EmailProvider: "whatsapp_cloud", WhatsAppCloudPhoneNumberID: "1", WhatsAppCloudAccessToken: "t", WhatsAppCloudAppSecret: "s"}},
		"incomplete whatsapp cloud":  {Notify: config.Notify{WhatsAppProvider: "whatsapp_cloud", WhatsAppCloudPhoneNumberID: "1"}},
		"incomplete smtp":            {Notify: config.Notify{EmailProvider: "smtp", SMTPHost: "h"}},
		"log whatsapp in production": {Env: "production", Notify: config.Notify{WhatsAppProvider: "log"}},
		"log email in production":    {Env: "production", Notify: config.Notify{EmailProvider: "log"}},
	}
	for name, cfg := range cases {
		if _, err := newNotifyParts(cfg, quietLog); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestLogProvidersAreFineOutsideProductionAndNothingIsFineToo(t *testing.T) {
	np, err := newNotifyParts(config.Config{Env: "staging", Notify: config.Notify{WhatsAppProvider: "log", EmailProvider: "log"}}, quietLog)
	if err != nil || len(np.InUse) != 2 || np.WhatsApp.Name() != "log_whatsapp" || np.Email.Name() != "log_email" {
		t.Fatalf("%+v %v", np, err)
	}
	np, err = newNotifyParts(config.Config{}, quietLog)
	if err != nil || len(np.InUse) != 0 {
		t.Fatalf("%+v %v", np, err)
	}
}

func TestOTPSenderProviderUsesTheWhatsAppProvider(t *testing.T) {
	np, _ := newNotifyParts(config.Config{Notify: config.Notify{WhatsAppProvider: "log"}}, quietLog)
	s, err := newOTPSender(config.Config{OTPSender: "provider", Env: "production"}, np, quietLog)
	if err != nil {
		t.Fatal(err)
	}
	if ps, ok := s.(notify.ProviderSender); !ok || ps.Provider.Name() != "log_whatsapp" {
		t.Fatalf("%T", s)
	}
	if _, err := newOTPSender(config.Config{OTPSender: "provider"}, notifyParts{}, quietLog); err == nil {
		t.Error("provider sender without a whatsapp provider")
	}
}

func TestWhatsAppGatewayWithACloudFallbackIsWiredForMessagesAndCodes(t *testing.T) {
	cfg := config.Config{Notify: config.Notify{
		WhatsAppProvider: "whatsapp_gateway", WhatsAppFallbackProvider: "whatsapp_cloud",
		WhatsAppGatewayBaseURL: "http://gateway.test", WhatsAppGatewayToken: "tok",
		WhatsAppCloudPhoneNumberID: "1", WhatsAppCloudAccessToken: "t", WhatsAppCloudAppSecret: "s",
	}}
	np, err := newNotifyParts(cfg, quietLog)
	if err != nil {
		t.Fatal(err)
	}
	if np.WhatsApp.Name() != "whatsapp_gateway" || np.WhatsAppFallback.Name() != "whatsapp_cloud" || len(np.InUse) != 2 ||
		np.InUse[0].Name() != "whatsapp_gateway" || np.InUse[1].Name() != "whatsapp_cloud" {
		t.Fatalf("%+v", np)
	}
	s, err := newOTPSender(config.Config{OTPSender: "provider"}, np, quietLog)
	if err != nil {
		t.Fatal(err)
	}
	if ps := s.(notify.ProviderSender); len(ps.Fallbacks) != 1 || ps.Fallbacks[0].Name() != "whatsapp_cloud" {
		t.Fatalf("%+v", ps)
	}
}

func TestWhatsAppFallbackSettingsAreChecked(t *testing.T) {
	gw := config.Notify{WhatsAppGatewayBaseURL: "http://g.test", WhatsAppGatewayToken: "t"}
	cases := map[string]func(n *config.Notify){
		"gateway without a token":    func(n *config.Notify) { n.WhatsAppProvider, n.WhatsAppGatewayToken = "whatsapp_gateway", "" },
		"gateway without a base url": func(n *config.Notify) { n.WhatsAppProvider, n.WhatsAppGatewayBaseURL = "whatsapp_gateway", "" },
		"fallback without a main":    func(n *config.Notify) { n.WhatsAppFallbackProvider = "log" },
		"fallback equals main": func(n *config.Notify) {
			n.WhatsAppProvider, n.WhatsAppFallbackProvider = "whatsapp_gateway", "whatsapp_gateway"
		},
		"unknown fallback":           func(n *config.Notify) { n.WhatsAppProvider, n.WhatsAppFallbackProvider = "whatsapp_gateway", "pigeon" },
		"email provider as fallback": func(n *config.Notify) { n.WhatsAppProvider, n.WhatsAppFallbackProvider = "whatsapp_gateway", "smtp" },
	}
	for name, mod := range cases {
		n := gw
		mod(&n)
		if _, err := newNotifyParts(config.Config{Notify: n}, quietLog); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
