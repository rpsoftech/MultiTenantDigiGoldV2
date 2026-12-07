package vendorapp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// harness is a migrated throwaway database with the service wired on top of the restricted application role.
type harness struct {
	t     *testing.T
	admin *pgxpool.Pool // owner: seeds data and bypasses row-level security
	app   *pgxpool.Pool // the role the service runs as
	svc   *Service
	url   string // base URL of the running Fiber app
	app2  *fiber.App
	log   *bytes.Buffer
}

const opPassword = "operator-password-123"

func newDBs(t *testing.T) (admin, app *pgxpool.Pool) {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("REQUIRE_TEST_DB") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	root, err := pgxpool.New(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "v_" + strings.ToLower(strings.NewReplacer("/", "_", "-", "_").Replace(t.Name()))
	if len(name) > 40 {
		name = name[:40]
	}
	name += "_" + base64.RawURLEncoding.EncodeToString(b)
	name = strings.NewReplacer("-", "x", "_", "_").Replace(name)
	if _, err := root.Exec(ctx, `CREATE DATABASE "`+name+`"`); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(base)
	u.Path = "/" + name
	admin, err = pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	app, err = Connect(ctx, u.String(), "") // role set after migration, the role does not exist before
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		app.Close()
		admin.Close()
		_, _ = root.Exec(context.Background(), `DROP DATABASE IF EXISTS "`+name+`" WITH (FORCE)`)
		root.Close()
	})
	_, file, _, _ := runtime.Caller(0)
	dir := filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "db", "migrations")
	files, _ := filepath.Glob(filepath.Join(dir, "*.sql"))
	sort.Strings(files)
	// The API migration runner owns this table, and migration 0002 revokes it from the application role.
	if _, err := admin.Exec(ctx, "CREATE TABLE schema_migrations (version text PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		sql, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := admin.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("%s: %v", filepath.Base(f), err)
		}
	}
	app.Close()
	app, err = Connect(ctx, u.String(), "digigold_app")
	if err != nil {
		t.Fatal(err)
	}
	return admin, app
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	admin, app := newDBs(t)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, err := NewSecretBox(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, admin: admin, app: app, log: &bytes.Buffer{}}
	h.svc = &Service{Store: NewStore(app), Box: box, RateMaxAge: 5 * time.Minute}
	api := &API{Svc: h.svc, Window: 5 * time.Minute, Pinger: h.svc.Store}
	op := &Operator{Svc: h.svc, User: "operator", Password: opPassword}
	h.app2 = NewApp(api, op, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h.url = "http://" + ln.Addr().String()
	go func() { _ = h.app2.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = h.app2.Shutdown() })
	return h
}

type tenantFx struct {
	ID     int64
	UUID   string
	KeyID  string
	Secret string
}

// tenant seeds a tenant and one credential.
func (h *harness) tenant(name, status string) tenantFx {
	h.t.Helper()
	var f tenantFx
	if err := h.admin.QueryRow(context.Background(),
		"INSERT INTO tenants (name, status) VALUES ($1, $2::tenant_status_t) RETURNING id, uuid::text", name, status).
		Scan(&f.ID, &f.UUID); err != nil {
		h.t.Fatal(err)
	}
	c, err := h.svc.CreateClient(context.Background(), "test", f.ID, "main")
	if err != nil {
		h.t.Fatal(err)
	}
	f.KeyID, f.Secret = c.KeyID, c.Secret
	return f
}

func (h *harness) rate(metal string, paiseG int64) Rate {
	h.t.Helper()
	r, _, err := h.svc.PublishRate(context.Background(), "test", metal, paiseG, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

type resp struct {
	Status int
	Header http.Header
	Body   []byte
}

func (r resp) json(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		t.Fatalf("body %q: %v", r.Body, err)
	}
}

func (r resp) code(t *testing.T) string {
	t.Helper()
	var e apiError
	r.json(t, &e)
	return e.Error.Code
}

// call sends a signed request.
func (h *harness) call(f tenantFx, method, path string, body any, hdr map[string]string) resp {
	return h.callAt(f, time.Now(), method, path, body, hdr)
}

func (h *harness) callAt(f tenantFx, at time.Time, method, path string, body any, hdr map[string]string) resp {
	h.t.Helper()
	r, err := h.tryCall(f, at, method, path, body, hdr)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

// tryCall never touches t, so it is safe to run in a goroutine. The caller asserts on the test goroutine.
func (h *harness) tryCall(f tenantFx, at time.Time, method, path string, body any, hdr map[string]string) (resp, error) {
	var raw []byte
	switch b := body.(type) {
	case nil:
	case []byte:
		raw = b
	default:
		raw, _ = json.Marshal(b)
	}
	req, err := http.NewRequest(method, h.url+path, bytes.NewReader(raw))
	if err != nil {
		return resp{}, err
	}
	SignRequest(req, f.KeyID, f.Secret, at, raw)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	return doErr(req)
}

func do(t *testing.T, req *http.Request) resp {
	t.Helper()
	r, err := doErr(req)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func doErr(req *http.Request) (resp, error) {
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return resp{}, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return resp{Status: res.StatusCode, Header: res.Header, Body: b}, err
}

func idem(k string) map[string]string { return map[string]string{"Idempotency-Key": k} }

func (h *harness) count(table string, where string, args ...any) int {
	h.t.Helper()
	var n int
	if err := h.admin.QueryRow(context.Background(), "SELECT count(*) FROM "+table+" WHERE "+where, args...).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

func mustReq(method, url string) *http.Request {
	r, err := http.NewRequest(method, url, nil)
	if err != nil {
		panic(err)
	}
	return r
}

// mustClientUUID returns the public id of the tenant's only credential.
func mustClientUUID(t *testing.T, h *harness, f tenantFx) string {
	t.Helper()
	list, err := h.svc.ListClients(context.Background(), f.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("%v %v", list, err)
	}
	return list[0].UUID
}

func nopBody(s string) io.ReadCloser { return io.NopCloser(strings.NewReader(s)) }

// seedPurchaseAt inserts a purchase at an exact instant, for boundary tests.
func (h *harness) seedPurchaseAt(f tenantFx, ts string, mg int64) {
	h.t.Helper()
	ctx := context.Background()
	var rateID, clientID int64
	if err := h.admin.QueryRow(ctx, "INSERT INTO vendor_rates (metal, rate_paise_g, as_of, published_by) VALUES ('gold', 7500000, now(), 'seed') RETURNING id").Scan(&rateID); err != nil {
		h.t.Fatal(err)
	}
	if err := h.admin.QueryRow(ctx, "SELECT id FROM vendor_clients WHERE key_id = $1", f.KeyID).Scan(&clientID); err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.admin.Exec(ctx, `INSERT INTO vendor_purchases (tenant_id, client_id, idempotency_key, request_hash, metal, quantity_mg,
		rate_id, rate_paise_g, amount_paise, created_at) VALUES ($1,$2,$3,$4,'gold',$5,$6,7500000,$7,$8::timestamptz)`,
		f.ID, clientID, "seed-at-"+ts, make([]byte, 32), mg, rateID, AmountPaise(mg, 7_500_000), ts); err != nil {
		h.t.Fatal(err)
	}
}
