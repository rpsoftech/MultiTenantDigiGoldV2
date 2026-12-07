package vendorapp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// harness is a migrated throwaway database with the service wired on top of the restricted application role.
type harness struct {
	t     *testing.T
	admin *pgxpool.Pool // owner: seeds data and bypasses row-level security
	app   *pgxpool.Pool // the role the service runs as
	svc   *Service
	api   *httptest.Server
	op    *httptest.Server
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
	h.api = httptest.NewServer(api.Handler())
	op := &Operator{Svc: h.svc, User: "operator", Password: opPassword}
	h.op = httptest.NewServer(op.Handler())
	t.Cleanup(func() { h.api.Close(); h.op.Close() })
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
	var raw []byte
	switch b := body.(type) {
	case nil:
	case []byte:
		raw = b
	default:
		raw, _ = json.Marshal(b)
	}
	req, err := http.NewRequest(method, h.api.URL+path, bytes.NewReader(raw))
	if err != nil {
		h.t.Fatal(err)
	}
	SignRequest(req, f.KeyID, f.Secret, at, raw)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	return do(h.t, req)
}

func do(t *testing.T, req *http.Request) resp {
	t.Helper()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{Status: res.StatusCode, Header: res.Header, Body: b}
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

func newRecorder() *httptest.ResponseRecorder { return httptest.NewRecorder() }
