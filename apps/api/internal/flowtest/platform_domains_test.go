package flowtest_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// edgeIP is the address the test platform's DNS targets have.
const edgeIP = "192.0.2.10"

type fakeDNS struct {
	mu      sync.Mutex
	records map[string][]string
}

func (f *fakeDNS) set(host string, addrs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records[host] = addrs
}

func (f *fakeDNS) LookupHost(_ context.Context, host string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a, ok := f.records[host]; ok {
		return a, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// domainWorld is the app with a tenant cache that never expires, so only an invalidation makes a change show.
type domainWorld struct {
	e   *flowtest.Env
	app *fiber.App
	dns *fakeDNS
	god admin
}

func newDomainWorld(t *testing.T) *domainWorld {
	t.Helper()
	e := flowtest.New(t)
	w := &domainWorld{e: e, dns: &fakeDNS{records: map[string][]string{}}, god: signUp(t, e, "boss@platform.test", auth.PlatformGod)}
	w.dns.set("edge.platform.example", edgeIP)
	w.app = appWith(t, e, func(d *server.Deps) {
		d.Resolver = &tenancy.Resolver{Store: tenancy.PGStore{Pool: e.DB.App}, Cache: &memCache{m: map[string][]byte{}}}
		d.TLSAskToken = "ask"
		d.Domains = tenancy.DomainPolicy{PlatformDomain: "platform.example", Targets: []string{"edge.platform.example"}, Lookup: w.dns}
	})
	reverify(t, e, w.god)
	return w
}

// shop asks the public tenant route on host and returns the status and the shop name.
func (w *domainWorld) shop(t *testing.T, host string) (int, string) {
	t.Helper()
	status, body := send(t, w.app, host, "", http.MethodGet, "/v1/tenant", "")
	var out struct{ Name string }
	_ = json.Unmarshal([]byte(body), &out)
	return status, out.Name
}

func (w *domainWorld) certificate(t *testing.T, domain string) int {
	t.Helper()
	status, _ := send(t, w.app, "api:8080", "", http.MethodGet, "/internal/tls/ask?token=ask&domain="+domain, "")
	return status
}

type tenantAnswer struct {
	Name    string   `json:"name"`
	Domains []string `json:"domains"`
	Records []struct {
		Domain     string  `json:"domain"`
		Primary    bool    `json:"primary"`
		VerifiedAt *string `json:"verified_at"`
	} `json:"domain_records"`
	Error struct{ Code string } `json:"error"`
}

// change calls a platform route about tn as the god user.
func (w *domainWorld) change(t *testing.T, tn testutil.Tenant, method, path, body string) (int, tenantAnswer) {
	t.Helper()
	status, raw := send(t, w.app, platformHost.Domain, w.god.token, method, "/platform/v1/tenants/"+tn.UUID+path, body)
	var out tenantAnswer
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("%s %s: %d %q", method, path, status, raw)
	}
	return status, out
}

func (w *domainWorld) must(t *testing.T, want int, tn testutil.Tenant, method, path, body string) tenantAnswer {
	t.Helper()
	status, out := w.change(t, tn, method, path, body)
	if status != want {
		t.Fatalf("%s %s %s: %d %s, want %d", method, path, body, status, out.Error.Code, want)
	}
	return out
}

func (w *domainWorld) refused(t *testing.T, status int, code string, tn testutil.Tenant, method, path, body string) {
	t.Helper()
	got, out := w.change(t, tn, method, path, body)
	if got != status || out.Error.Code != code {
		t.Errorf("%s %s %s: %d %s, want %d %s", method, path, body, got, out.Error.Code, status, code)
	}
}

// add adds a domain to tn, points it at the platform and verifies it.
func (w *domainWorld) add(t *testing.T, tn testutil.Tenant, domain string) {
	t.Helper()
	w.must(t, 201, tn, http.MethodPost, "/domains", `{"domain":"`+domain+`"}`)
	w.dns.set(domain, edgeIP)
	w.must(t, 200, tn, http.MethodPost, "/domains/"+domain+"/verify", "")
}

func (w *domainWorld) audited(t *testing.T, tn testutil.Tenant, action string) int {
	t.Helper()
	return w.e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = $1 AND tenant_id = $2 AND actor_type = 'platform' AND actor_id = $3`,
		action, tn.ID, w.god.id)
}

func TestANewDomainOpensTheShopOnlyOnceVerified(t *testing.T) {
	w := newDomainWorld(t)
	a := w.e.A
	// Asked before it exists, so "unknown" is cached and has to be dropped.
	if s, _ := w.shop(t, "new.example.test"); s != 404 {
		t.Fatalf("before: %d", s)
	}

	got := w.must(t, 201, a, http.MethodPost, "/domains", `{"domain":" NEW.Example.test. "}`)
	if len(got.Records) != 2 || got.Records[1].Domain != "new.example.test" || got.Records[1].Primary || got.Records[1].VerifiedAt != nil {
		t.Fatalf("added: %+v", got.Records)
	}
	// A repeat changes nothing.
	w.must(t, 200, a, http.MethodPost, "/domains", `{"domain":"new.example.test"}`)
	if s, _ := w.shop(t, "new.example.test"); s != 404 {
		t.Fatalf("unverified domain answered %d", s)
	}
	if s := w.certificate(t, "new.example.test"); s != 404 {
		t.Fatalf("unverified domain gets a certificate: %d", s)
	}
	w.refused(t, 409, "domain_not_verified", a, http.MethodPut, "/domains/new.example.test/primary", "")

	// No address, another address, and one address of two elsewhere.
	w.refused(t, 409, "domain_not_pointing", a, http.MethodPost, "/domains/new.example.test/verify", "")
	w.dns.set("new.example.test", "198.51.100.7")
	w.refused(t, 409, "domain_not_pointing", a, http.MethodPost, "/domains/new.example.test/verify", "")
	w.dns.set("new.example.test", edgeIP, "2001:db8::7")
	w.refused(t, 409, "domain_not_pointing", a, http.MethodPost, "/domains/new.example.test/verify", "")
	if s, _ := w.shop(t, "new.example.test"); s != 404 {
		t.Fatalf("still unverified, answered %d", s)
	}

	w.dns.set("new.example.test", edgeIP)
	got = w.must(t, 200, a, http.MethodPost, "/domains/new.example.test/verify", "")
	if got.Records[1].VerifiedAt == nil {
		t.Fatalf("verified_at not set: %+v", got.Records)
	}
	w.must(t, 200, a, http.MethodPost, "/domains/new.example.test/verify", "")
	if s, name := w.shop(t, "new.example.test"); s != 200 || name != "Shop A" {
		t.Fatalf("new domain: %d %q", s, name)
	}
	if s := w.certificate(t, "new.example.test"); s != 200 {
		t.Fatalf("certificate: %d", s)
	}

	got = w.must(t, 200, a, http.MethodPut, "/domains/new.example.test/primary", "")
	if !slices.Equal(got.Domains, []string{"new.example.test", a.Domain}) || !got.Records[0].Primary || got.Records[1].Primary {
		t.Fatalf("primary: %+v", got)
	}
	w.must(t, 200, a, http.MethodPut, "/domains/new.example.test/primary", "")
	w.refused(t, 409, "primary_domain", a, http.MethodDelete, "/domains/new.example.test", "")

	// Cached as the shop's, then removed.
	if s, _ := w.shop(t, a.Domain); s != 200 {
		t.Fatalf("old domain: %d", s)
	}
	got = w.must(t, 200, a, http.MethodDelete, "/domains/"+a.Domain, "")
	if !slices.Equal(got.Domains, []string{"new.example.test"}) {
		t.Fatalf("after removal: %v", got.Domains)
	}
	if s, _ := w.shop(t, a.Domain); s != 404 {
		t.Fatalf("removed domain answered %d", s)
	}
	if s := w.certificate(t, a.Domain); s != 404 {
		t.Fatalf("removed domain gets a certificate: %d", s)
	}
	w.refused(t, 409, "last_domain", a, http.MethodDelete, "/domains/new.example.test", "")
	if s, _ := w.shop(t, w.e.B.Domain); s != 200 {
		t.Fatalf("the other shop: %d", s)
	}

	for _, action := range []string{"tenant_domain_added", "tenant_domain_verified", "tenant_primary_domain_changed", "tenant_domain_removed"} {
		if n := w.audited(t, a, action); n != 1 {
			t.Errorf("%s: %d audit rows, want 1", action, n)
		}
	}
	if n := w.e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'tenant_primary_domain_changed' AND detail->>'from' = $1`, a.Domain); n != 1 {
		t.Errorf("the old primary is not in the audit row")
	}
}

func TestDomainChangesThatAreRefused(t *testing.T) {
	w := newDomainWorld(t)
	a, b := w.e.A, w.e.B
	add := func(status int, code, domain string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"domain": domain})
		w.refused(t, status, code, a, http.MethodPost, "/domains", string(body))
	}
	add(409, "domain_taken", b.Domain)
	add(409, "domain_taken", strings.ToUpper(b.Domain)+":443")
	add(409, "platform_domain", "platform.example")
	add(409, "platform_domain", "Edge.Platform.Example")
	for _, bad := range []string{"localhost", "192.0.2.1", "[2001:db8::1]", "https://shop.example.test", "shop.example.test/admin", "*.example.test", "bücher.example.test", "a b.test"} {
		add(400, "bad_request", bad)
	}
	for _, path := range []string{"/domains/" + b.Domain, "/domains/nobody.example.test"} {
		w.refused(t, 404, "not_found", a, http.MethodDelete, path, "")
		w.refused(t, 404, "not_found", a, http.MethodPut, path+"/primary", "")
		w.refused(t, 404, "not_found", a, http.MethodPost, path+"/verify", "")
	}
	w.refused(t, 409, "last_domain", a, http.MethodDelete, "/domains/"+a.Domain, "")
	if n := w.e.Count(t, `SELECT count(*) FROM tenant_domains`); n != 2 {
		t.Fatalf("%d domains, want the 2 from before", n)
	}
	// A subdomain of the platform domain is a shop's like any other.
	w.must(t, 201, a, http.MethodPost, "/domains", `{"domain":"a.platform.example"}`)

	// Onboarding cannot take the name shops point at, and a domain another shop has added is taken, verified or not.
	for domain, code := range map[string]string{"edge.platform.example": "platform_domain", "a.platform.example": "domain_taken"} {
		status, raw := send(t, w.app, platformHost.Domain, w.god.token, http.MethodPost, "/platform/v1/tenants",
			`{"name":"Shop C","domain":"`+domain+`","owner_email":"owner@c.test","owner_password":"`+flowtest.Password+`"}`)
		if status != 409 || !strings.Contains(raw, code) {
			t.Errorf("onboard on %s: %d %s, want 409 %s", domain, status, raw, code)
		}
	}
	status, raw := send(t, w.app, platformHost.Domain, w.god.token, http.MethodPost, "/platform/v1/tenants",
		`{"name":"Shop C","domain":"c.example.test","owner_email":"owner@c.test","owner_password":"`+flowtest.Password+`"}`)
	if status != 201 {
		t.Fatalf("onboard: %d %s", status, raw)
	}
	if n := w.e.Count(t, `SELECT count(*) FROM tenant_domains WHERE domain = 'c.example.test' AND is_primary AND verified_at IS NOT NULL`); n != 1 {
		t.Fatal("the domain given at onboarding is not verified")
	}
	if s, name := w.shop(t, "c.example.test"); s != 200 || name != "Shop C" {
		t.Fatalf("onboarded shop: %d %q", s, name)
	}
}

func TestDomainChangesNeedAFreshCodeAndAGod(t *testing.T) {
	w := newDomainWorld(t)
	sup := signUp(t, w.e, "help@platform.test", auth.PlatformSupport)
	reverify(t, w.e, sup)
	w.e.Clock.Advance(6 * time.Minute) // a code stays fresh for 5
	routes := []struct{ method, path, body string }{
		{http.MethodPut, "/name", `{"name":"New"}`},
		{http.MethodPost, "/domains", `{"domain":"x.example.test"}`},
		{http.MethodPost, "/domains/" + w.e.A.Domain + "/verify", ""},
		{http.MethodPut, "/domains/" + w.e.A.Domain + "/primary", ""},
		{http.MethodDelete, "/domains/" + w.e.A.Domain, ""},
	}
	for _, r := range routes {
		w.refused(t, 403, "reverify_required", w.e.A, r.method, r.path, r.body)
		status, _ := send(t, w.app, platformHost.Domain, sup.token, r.method, "/platform/v1/tenants/"+w.e.A.UUID+r.path, r.body)
		if status != 403 {
			t.Errorf("%s %s as support: %d", r.method, r.path, status)
		}
	}
	// Reading stays open to support.
	status, raw := send(t, w.app, platformHost.Domain, sup.token, http.MethodGet, "/platform/v1/tenants/"+w.e.A.UUID, "")
	if status != 200 || !strings.Contains(raw, `"domain_records"`) {
		t.Fatalf("support reads: %d %s", status, raw)
	}
}

func TestTwoShopsCannotGetOneDomain(t *testing.T) {
	w := newDomainWorld(t)
	for i := range 5 {
		domain := "race" + string(rune('a'+i)) + ".example.test"
		var (
			wg     sync.WaitGroup
			status [2]int
		)
		for j, tn := range []testutil.Tenant{w.e.A, w.e.B} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				status[j], _ = send(t, w.app, platformHost.Domain, w.god.token, http.MethodPost,
					"/platform/v1/tenants/"+tn.UUID+"/domains", `{"domain":"`+domain+`"}`)
			}()
		}
		wg.Wait()
		slices.Sort(status[:])
		if status != [2]int{201, 409} {
			t.Fatalf("%s: %v, want one 201 and one 409", domain, status)
		}
		if n := w.e.Count(t, `SELECT count(*) FROM tenant_domains WHERE domain = $1`, domain); n != 1 {
			t.Fatalf("%s: %d rows", domain, n)
		}
	}
}

func TestPlatformRenamesAShop(t *testing.T) {
	w := newDomainWorld(t)
	a := w.e.A
	if _, name := w.shop(t, a.Domain); name != "Shop A" {
		t.Fatalf("before: %q", name)
	}
	for _, bad := range []string{"", "   ", strings.Repeat("x", tenancy.MaxNameLength+1), "two\nlines"} {
		body, _ := json.Marshal(map[string]string{"name": bad})
		w.refused(t, 400, "bad_request", a, http.MethodPut, "/name", string(body))
	}
	if got := w.must(t, 200, a, http.MethodPut, "/name", `{"name":"  Ratna Jewellers "}`); got.Name != "Ratna Jewellers" {
		t.Fatalf("answer: %q", got.Name)
	}
	if _, name := w.shop(t, a.Domain); name != "Ratna Jewellers" {
		t.Fatalf("shop shows %q", name)
	}
	if _, name := w.shop(t, w.e.B.Domain); name != "Shop B" {
		t.Fatalf("other shop shows %q", name)
	}
	w.must(t, 200, a, http.MethodPut, "/name", `{"name":"Ratna Jewellers"}`)
	if n := w.audited(t, a, "tenant_renamed"); n != 1 {
		t.Fatalf("%d audit rows, want 1", n)
	}
}

// A domain that leaves one shop and is taken by another carries nothing of the first one with it.
func TestASessionStaysWithItsShopWhenADomainMoves(t *testing.T) {
	w := newDomainWorld(t)
	w.add(t, w.e.A, "moving.example.test")
	owner := w.e.Staff(t, w.e.A, "owner@a.test", auth.RoleOwner)
	me := func() int {
		t.Helper()
		s, _ := send(t, w.app, "moving.example.test", owner.Token, http.MethodGet, "/v1/auth/me", "")
		return s
	}
	if s := me(); s != 200 {
		t.Fatalf("owner on the domain of the shop: %d", s)
	}
	w.must(t, 200, w.e.A, http.MethodDelete, "/domains/moving.example.test", "")
	if s := me(); s != 404 {
		t.Fatalf("removed domain: %d", s)
	}
	w.add(t, w.e.B, "moving.example.test")
	if s, name := w.shop(t, "moving.example.test"); s != 200 || name != "Shop B" {
		t.Fatalf("moved domain: %d %q", s, name)
	}
	if s := me(); s != 401 {
		t.Fatalf("a session of shop A on shop B: %d", s)
	}
}
