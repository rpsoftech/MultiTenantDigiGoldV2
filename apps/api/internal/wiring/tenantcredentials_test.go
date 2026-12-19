package wiring

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

type staticSource struct {
	cfg   notify.TenantConfig
	found bool
}

func (s staticSource) TenantConfig(context.Context, notify.Channel) (notify.TenantConfig, bool, error) {
	return s.cfg, s.found, nil
}

func envCloud() config.Config {
	return config.Config{Notify: config.Notify{
		WhatsAppProvider: "whatsapp_cloud", EmailProvider: "smtp",
		WhatsAppCloudPhoneNumberID: "env-phone", WhatsAppCloudAccessToken: "env-token", WhatsAppCloudAppSecret: "env-secret",
		SMTPHost: "smtp.example.com", SMTPFrom: "a@example.com",
	}}
}

func TestWithoutASourceNothingIsWrapped(t *testing.T) {
	np, err := newNotifyPartsWith(envCloud(), quietLog, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, wrapped := np.WhatsApp.(*notify.TenantProvider); wrapped || len(np.WhatsAppMore) != 0 {
		t.Fatal("providers were wrapped without per-tenant credentials")
	}
}

func TestWithASourceEnvironmentProvidersComeFirstAndTenantsCanChooseOthers(t *testing.T) {
	np, err := newNotifyPartsWith(envCloud(), quietLog, staticSource{})
	if err != nil {
		t.Fatal(err)
	}
	names := func(ps []notify.Provider) (out []string) {
		for _, p := range ps {
			out = append(out, p.Name())
		}
		return
	}
	if got := names(np.InUse); len(got) != 3 || got[0] != "whatsapp_cloud" || got[1] != "whatsapp_gateway" || got[2] != "smtp" {
		t.Fatalf("chain = %v", got)
	}
	// The registry keeps the plain providers: delivery callbacks are verified against them.
	p, err := np.Registry.Get("whatsapp_cloud")
	if err != nil {
		t.Fatal(err)
	}
	if _, wrapped := p.(*notify.TenantProvider); wrapped {
		t.Fatal("the registry holds a wrapped provider")
	}
	// The one time code sender walks the same chain.
	s, err := newOTPSender(config.Config{OTPSender: "provider"}, np, quietLog)
	if err != nil {
		t.Fatal(err)
	}
	if ps := s.(notify.ProviderSender); len(ps.Fallbacks) != 1 || ps.Fallbacks[0].Name() != "whatsapp_gateway" {
		t.Fatalf("otp chain %+v", ps)
	}
}

func TestWithASourceAChannelNeedsNoEnvironmentProvider(t *testing.T) {
	np, err := newNotifyPartsWith(config.Config{}, quietLog, staticSource{})
	if err != nil {
		t.Fatal(err)
	}
	if np.WhatsApp == nil || np.Email == nil || len(np.InUse) != 3 {
		t.Fatalf("%+v", np)
	}
	// With no tenant configuration and no environment provider, nothing can carry the message.
	_, _, err = notify.SendWithFailover(context.Background(), np.InUse, notify.Message{To: notify.Recipient{Phone: "9876543210"}})
	if err == nil {
		t.Fatal("a message was sent with no provider")
	}
}

// The tenant's own WhatsApp account carries that tenant's messages; with no tenant configuration the platform's
// environment account does.
func TestSendUsesTheTenantsOwnAccount(t *testing.T) {
	var auth, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		_, _ = io.Copy(io.Discard, r.Body)
		_ = json.NewEncoder(w).Encode(map[string]any{"messages": []map[string]string{{"id": "wamid.1"}}})
	}))
	defer srv.Close()
	tenantCloudAPIBase = srv.URL
	t.Cleanup(func() { tenantCloudAPIBase = "" })
	cfg := envCloud()
	cfg.Notify.WhatsAppCloudAPIBase = srv.URL

	c, _ := notify.Render(notify.KindOTPLogin, map[string]string{"otp": "123456"})
	m := notify.Message{ID: "m1", Kind: notify.KindOTPLogin, To: notify.Recipient{Phone: "9876543210"}, Content: c}

	tenant := staticSource{found: true, cfg: notify.TenantConfig{Provider: "whatsapp_cloud", Key: "7/whatsapp/1",
		Fields: map[string]string{"phone_number_id": "tenant-phone", "access_token": "tenant-token", "app_secret": "tenant-secret"}}}
	np, err := newNotifyPartsWith(cfg, quietLog, tenant)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := notify.SendWithFailover(context.Background(), np.InUse[:1], m); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer tenant-token" || path != "/tenant-phone/messages" {
		t.Fatalf("tenant account: %q %q", auth, path)
	}

	np, err = newNotifyPartsWith(cfg, quietLog, staticSource{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := notify.SendWithFailover(context.Background(), np.InUse[:1], m); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer env-token" || path != "/env-phone/messages" {
		t.Fatalf("environment account: %q %q", auth, path)
	}

	// A tenant on another provider than the environment's: the environment provider steps aside.
	gw := staticSource{found: true, cfg: notify.TenantConfig{Provider: "whatsapp_gateway", Key: "7/whatsapp/2", Fields: map[string]string{"base_url": srv.URL, "token": "t"}}}
	np, _ = newNotifyPartsWith(cfg, quietLog, gw)
	used, _, _ := notify.SendWithFailover(context.Background(), np.InUse[:2], m)
	if used == nil || used.Name() != "whatsapp_gateway" {
		t.Fatalf("used %v, want the gateway the tenant configured", used)
	}
}
