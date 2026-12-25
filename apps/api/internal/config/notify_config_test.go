package config

import "testing"

func TestNotifySettingsAreReadFromTheEnvironment(t *testing.T) {
	cfg, err := LoadFrom(lookup(map[string]string{
		"DATABASE_URL": "postgres://x", "NOTIFY_WHATSAPP_PROVIDER": "WhatsApp_Cloud", "NOTIFY_EMAIL_PROVIDER": "SMTP",
		"WHATSAPP_CLOUD_PHONE_NUMBER_ID": "123", "WHATSAPP_CLOUD_ACCESS_TOKEN": "tok", "WHATSAPP_CLOUD_APP_SECRET": "sec",
		"SMTP_HOST": "smtp.example.com", "SMTP_PORT": "2525", "SMTP_USERNAME": "u", "SMTP_PASSWORD": "p", "SMTP_FROM": "a@example.com",
	}))
	if err != nil {
		t.Fatal(err)
	}
	n := cfg.Notify
	if n.WhatsAppProvider != "whatsapp_cloud" || n.EmailProvider != "smtp" || n.WhatsAppCloudPhoneNumberID != "123" ||
		n.WhatsAppCloudAccessToken != "tok" || n.WhatsAppCloudAppSecret != "sec" || n.SMTPHost != "smtp.example.com" ||
		n.SMTPPort != "2525" || n.SMTPUsername != "u" || n.SMTPPassword != "p" || n.SMTPFrom != "a@example.com" {
		t.Fatalf("%+v", n)
	}
	cfg, _ = LoadFrom(lookup(map[string]string{"DATABASE_URL": "postgres://x"}))
	if cfg.Notify != (Notify{}) {
		t.Fatalf("defaults: %+v", cfg.Notify)
	}
}

func TestWhatsAppGatewaySettingsAreReadFromTheEnvironment(t *testing.T) {
	cfg, err := LoadFrom(lookup(map[string]string{
		"DATABASE_URL": "postgres://x", "NOTIFY_WHATSAPP_PROVIDER": "whatsapp_gateway", "NOTIFY_WHATSAPP_FALLBACK_PROVIDER": "WhatsApp_Cloud",
		"WHATSAPP_GATEWAY_BASE_URL": "https://gw.example.com", "WHATSAPP_GATEWAY_TOKEN": "tok",
	}))
	if err != nil {
		t.Fatal(err)
	}
	n := cfg.Notify
	if n.WhatsAppProvider != "whatsapp_gateway" || n.WhatsAppFallbackProvider != "whatsapp_cloud" ||
		n.WhatsAppGatewayBaseURL != "https://gw.example.com" || n.WhatsAppGatewayToken != "tok" {
		t.Fatalf("%+v", n)
	}
}
