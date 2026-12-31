package flowtest

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/backup"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// Tenant export tests: the real database, the real auth and HTTP layer, an in-memory store and the real export service.

const (
	fullPAN     = "ABCDE1234F"
	maskedPAN   = "XXXXXX234F"
	fullAadhaar = "123456789012"
)

type exportWorld struct {
	e                *Env
	ownerA, counterA Session
	ownerB           Session
	custA, custB     Session
	phoneA, phoneB   string
}

var istZone = time.FixedZone("IST", 19800)

func newExportWorld(t *testing.T) *exportWorld {
	t.Helper()
	e := New(t)
	e.Clock.Set(time.Date(2026, 12, 21, 12, 0, 0, 0, istZone).UTC())
	w := &exportWorld{e: e, phoneA: "9800000011", phoneB: "9800000022"}
	w.ownerA = e.Staff(t, e.A, "owner@a.test", "owner")
	w.counterA = e.Staff(t, e.A, "counter@a.test", "counter_staff")
	w.ownerB = e.Staff(t, e.B, "owner@b.test", "owner")
	w.custA = e.Customer(t, e.A, w.phoneA)
	w.custB = e.Customer(t, e.B, w.phoneB)
	// Masked KYC fields only: the platform has no column for a full number.
	for _, tn := range []testutil.Tenant{e.A, e.B} {
		if _, err := e.DB.Admin.Exec(context.Background(),
			`UPDATE customers SET kyc_pan_masked = $2, kyc_aadhaar_last4 = '9012' WHERE tenant_id = $1`, tn.ID, maskedPAN); err != nil {
			t.Fatal(err)
		}
	}
	e.Fund(t, w.ownerA, w.custA, "gold", 500_000)
	e.Fund(t, w.ownerB, w.custB, "gold", 700_000)
	return w
}

func (w *exportWorld) request(t *testing.T, key string) Resp {
	t.Helper()
	return w.e.Call(t, w.ownerA, "POST", "/v1/admin/exports", key, nil)
}

func (w *exportWorld) tick(t *testing.T) backup.ExportTick {
	t.Helper()
	res, err := w.e.Backup.ExportTick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (w *exportWorld) download(t *testing.T, tn testutil.Tenant, url string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest("GET", url, nil)
	req.Host = tn.Domain
	resp, err := w.e.App.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func unzip(t *testing.T, b []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = string(raw)
	}
	return out
}

// built requests, builds and links tenant A's export and returns its uuid and link.
func (w *exportWorld) built(t *testing.T, key string) (string, string) {
	t.Helper()
	r := w.request(t, key)
	if r.Status != 202 {
		t.Fatalf("request: %d %v", r.Status, r.Body)
	}
	id := r.Str("uuid")
	w.tick(t)
	got := w.e.Call(t, w.ownerA, "GET", "/v1/admin/exports/"+id, "", nil)
	if got.Str("status") != backup.StatusCompleted {
		t.Fatalf("export is %s: %v", got.Str("status"), got.Body)
	}
	l := w.e.Call(t, w.ownerA, "POST", "/v1/admin/exports/"+id+"/link", "", nil)
	if l.Status != 200 || l.Str("url") == "" {
		t.Fatalf("link: %d %v", l.Status, l.Body)
	}
	return id, l.Str("url")
}

func TestExportRequestIsIdempotentOwnerOnlyAndAudited(t *testing.T) {
	w := newExportWorld(t)
	r1 := w.request(t, "export-key-0001")
	if r1.Status != 202 || r1.Str("status") != "pending" || r1.Str("kind") != "on_demand" {
		t.Fatalf("first: %d %v", r1.Status, r1.Body)
	}
	r2 := w.request(t, "export-key-0001")
	if r2.Status != 200 || r2.Str("uuid") != r1.Str("uuid") {
		t.Fatalf("replay must return the same export: %d %v", r2.Status, r2.Body)
	}
	if n := w.e.Count(t, `SELECT count(*) FROM tenant_exports WHERE tenant_id = $1 AND kind = 'on_demand'`, w.e.A.ID); n != 1 {
		t.Fatalf("replay made %d exports", n)
	}
	if n := w.e.Count(t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action = 'export.requested'`, w.e.A.ID); n != 1 {
		t.Fatalf("want one audit row for the request, got %d", n)
	}
	if r := w.e.Call(t, w.ownerA, "POST", "/v1/admin/exports", "", nil); r.Status != 400 || r.ErrCode() != "idempotency_key_required" {
		t.Fatalf("no key: %d %v", r.Status, r.Body)
	}
	if r := w.e.Call(t, w.ownerA, "POST", "/v1/admin/exports", "short", nil); r.Status != 400 {
		t.Fatalf("short key: %d", r.Status)
	}
	// Only the owner: not counter staff, not a customer, not an anonymous caller.
	for name, s := range map[string]Session{"counter": w.counterA, "customer": w.custA, "anonymous": {Tenant: w.e.A}} {
		if r := w.e.Call(t, s, "POST", "/v1/admin/exports", "export-key-0002", nil); r.Status != 401 && r.Status != 403 {
			t.Errorf("%s may not request an export: %d", name, r.Status)
		}
		if r := w.e.Call(t, s, "GET", "/v1/admin/exports", "", nil); r.Status != 401 && r.Status != 403 {
			t.Errorf("%s may not list exports: %d", name, r.Status)
		}
	}
	// The same key in another tenant is its own export.
	rb := w.e.Call(t, w.ownerB, "POST", "/v1/admin/exports", "export-key-0001", nil)
	if rb.Status != 202 || rb.Str("uuid") == r1.Str("uuid") {
		t.Fatalf("tenant B: %d %v", rb.Status, rb.Body)
	}
}

func TestExportHoldsOnlyTheTenantsMaskedDataAndNoSecrets(t *testing.T) {
	w := newExportWorld(t)
	id, url := w.built(t, "export-key-0003")
	status, body := w.download(t, w.e.A, url)
	if status != 200 {
		t.Fatalf("download: %d %s", status, body)
	}
	files := unzip(t, body)
	var man backup.Manifest
	if err := json.Unmarshal([]byte(files["manifest.json"]), &man); err != nil || man.TenantUUID != w.e.A.UUID {
		t.Fatalf("manifest: %+v %v", man, err)
	}
	all := strings.Join(mapValues(files), "\n")
	// Tenant isolation: nothing of tenant B, by phone, by uuid, by domain or by staff email.
	for _, leak := range []string{w.phoneB, w.e.B.UUID, w.custB.UUID, w.e.B.Domain, "owner@b.test"} {
		if strings.Contains(all, leak) {
			t.Errorf("export of tenant A holds %q of tenant B", leak)
		}
	}
	for _, want := range []string{w.phoneA, w.custA.UUID, "owner@a.test", maskedPAN} {
		if !strings.Contains(all, want) {
			t.Errorf("export lacks %q", want)
		}
	}
	// KYC masked, no credentials.
	for _, bad := range []string{fullPAN, fullAadhaar, "password_hash", "otp_hash", "$argon2", "$2a$"} {
		if strings.Contains(all, bad) {
			t.Errorf("export holds %q", bad)
		}
	}
	for _, name := range []string{"customers", "wallets", "ledger_entries", "transactions", "staff_users", "audit_logs"} {
		if man.Tables[name] == 0 {
			t.Errorf("table %s has no rows in the manifest: %v", name, man.Tables)
		}
		if _, ok := files["tables/"+name+".json"]; !ok {
			t.Errorf("no file for %s", name)
		}
	}
	for name, raw := range files {
		var v any
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			t.Errorf("%s is not JSON: %v", name, err)
		}
	}
	// The register records what was built, and what is stored is sealed.
	g := w.e.Call(t, w.ownerA, "GET", "/v1/admin/exports/"+id, "", nil)
	if g.Str("sha256") == "" || g.Int("size_bytes") == 0 {
		t.Fatalf("register: %v", g.Body)
	}
	// The tick also made tenant A's nightly export: two objects, one of them this export's.
	keys, _ := w.e.BackupStore.List(context.Background(), "exports/"+w.e.A.UUID+"/")
	if len(keys) != 2 {
		t.Fatalf("objects: %v", keys)
	}
	key := keys[0]
	if !strings.Contains(key, id) {
		key = keys[1]
	}
	blob, _ := w.e.BackupStore.Get(context.Background(), key)
	if bytes.Contains(blob, []byte(w.phoneA)) || bytes.HasPrefix(blob, []byte("PK")) {
		t.Fatal("the stored export is not encrypted")
	}
	if n := w.e.Count(t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action IN ('export.link_issued', 'export.downloaded')`, w.e.A.ID); n != 2 {
		t.Fatalf("want link and download audited, got %d rows", n)
	}
}

func TestExportOfOneTenantIsInvisibleToAnother(t *testing.T) {
	w := newExportWorld(t)
	id, url := w.built(t, "export-key-0004")
	if r := w.e.Call(t, w.ownerB, "GET", "/v1/admin/exports/"+id, "", nil); r.Status != 404 {
		t.Fatalf("B reads A's export: %d", r.Status)
	}
	if r := w.e.Call(t, w.ownerB, "POST", "/v1/admin/exports/"+id+"/link", "", nil); r.Status != 404 {
		t.Fatalf("B links A's export: %d", r.Status)
	}
	for _, it := range w.e.Call(t, w.ownerB, "GET", "/v1/admin/exports", "", nil).Body["items"].([]any) {
		if it.(map[string]any)["uuid"] == id {
			t.Fatal("B lists A's export")
		}
	}
	// A's link on B's host is refused.
	if status, _ := w.download(t, w.e.B, url); status != 403 {
		t.Fatalf("A's link worked on B's host: %d", status)
	}
}

func TestExportLinkExpiresAndRejectsForgeries(t *testing.T) {
	w := newExportWorld(t)
	id, url := w.built(t, "export-key-0005")
	if status, _ := w.download(t, w.e.A, url); status != 200 {
		t.Fatalf("fresh link: %d", status)
	}
	if status, _ := w.download(t, w.e.A, url+"x"); status != 403 {
		t.Fatalf("tampered signature: %d", status)
	}
	if status, _ := w.download(t, w.e.A, "/v1/exports/download"); status != 403 {
		t.Fatalf("no token: %d", status)
	}
	w.e.Clock.Advance(backup.DefaultLinkTTL + time.Second)
	if status, _ := w.download(t, w.e.A, url); status != 403 {
		t.Fatalf("expired link: %d", status)
	}
	// A new link works again while the export itself is still kept.
	l := w.e.Call(t, w.ownerA, "POST", "/v1/admin/exports/"+id+"/link", "", nil)
	if status, _ := w.download(t, w.e.A, l.Str("url")); status != 200 {
		t.Fatalf("new link: %d", status)
	}
	// A pending export has no link.
	p := w.request(t, "export-key-0006")
	if r := w.e.Call(t, w.ownerA, "POST", "/v1/admin/exports/"+p.Str("uuid")+"/link", "", nil); r.Status != 409 {
		t.Fatalf("link of a pending export: %d %v", r.Status, r.Body)
	}
}

func TestExportExpiresAndItsObjectIsRemoved(t *testing.T) {
	w := newExportWorld(t)
	id, url := w.built(t, "export-key-0007")
	w.e.Clock.Advance(backup.DefaultOnDemandTTL + time.Hour)
	if res := w.tick(t); res.Expired < 1 {
		t.Fatalf("tick: %+v", res)
	}
	// Sessions are not what is tested here, so ask the service itself.
	ctx := w.e.Ctx(w.e.A)
	g, err := w.e.Backup.Get(ctx, id)
	if err != nil || g.Status != backup.StatusExpired {
		t.Fatalf("export: %+v %v", g, err)
	}
	keys, _ := w.e.BackupStore.List(ctx, "exports/"+w.e.A.UUID+"/")
	for _, k := range keys {
		if strings.Contains(k, id) {
			t.Fatalf("object kept after expiry: %v", keys)
		}
	}
	if status, _ := w.download(t, w.e.A, url); status != 403 {
		t.Fatalf("download after expiry: %d", status)
	}
	if _, err := w.e.Backup.IssueLink(ctx, backup.Caller{}, w.e.A.UUID, id); !errors.Is(err, backup.ErrNotReady) {
		t.Fatalf("link after expiry: %v", err)
	}
}

func TestNightlyExportIsQueuedOncePerTenantAndDay(t *testing.T) {
	w := newExportWorld(t)
	r1 := w.tick(t)
	if r1.Queued < 2 || r1.Built < 2 {
		t.Fatalf("first tick must export every active tenant: %+v", r1)
	}
	if r2 := w.tick(t); r2.Queued != 0 || r2.Built != 0 {
		t.Fatalf("a second tick the same day must do nothing: %+v", r2)
	}
	for _, tn := range []testutil.Tenant{w.e.A, w.e.B} {
		if n := w.e.Count(t, `SELECT count(*) FROM tenant_exports WHERE tenant_id = $1 AND kind = 'nightly' AND status = 'completed'`, tn.ID); n != 1 {
			t.Fatalf("tenant %s has %d nightly exports", tn.Domain, n)
		}
	}
	w.e.Clock.Advance(24 * time.Hour)
	if r3 := w.tick(t); r3.Queued < 2 {
		t.Fatalf("the next day needs a new export: %+v", r3)
	}
	// Before 01:00 IST nothing is queued for the new day yet.
	w.e.Clock.Set(time.Date(2026, 12, 23, 0, 30, 0, 0, istZone).UTC())
	if r4 := w.tick(t); r4.Queued != 0 {
		t.Fatalf("queued before 01:00 IST: %+v", r4)
	}
	// A tenant that is not active is not exported.
	if _, err := w.e.DB.Admin.Exec(context.Background(), `UPDATE tenants SET status = 'suspended' WHERE id = $1`, w.e.B.ID); err != nil {
		t.Fatal(err)
	}
	w.e.Clock.Advance(25 * time.Hour)
	if r5 := w.tick(t); r5.Queued != 1 {
		t.Fatalf("only the active tenant: %+v", r5)
	}
}

type putFailer struct {
	archive.Store
	fail bool
}

func (p *putFailer) Put(ctx context.Context, k string, b []byte) error {
	if p.fail {
		return errors.New("store unavailable")
	}
	return p.Store.Put(ctx, k, b)
}

func TestExportStaysPendingWhileTheStoreIsDownThenCompletes(t *testing.T) {
	w := newExportWorld(t)
	pf := &putFailer{Store: w.e.BackupStore, fail: true}
	w.e.Backup.Store = pf
	r := w.request(t, "export-key-0008")
	// Three builds fail (the request and both tenants' nightly exports), each counted once.
	if res, _ := w.e.Backup.ExportTick(context.Background()); res.Failed != 3 || res.Built != 0 {
		t.Fatalf("a store failure must be counted once per export: %+v", res)
	}
	if g := w.e.Call(t, w.ownerA, "GET", "/v1/admin/exports/"+r.Str("uuid"), "", nil); g.Str("status") != "pending" {
		t.Fatalf("status %s", g.Str("status"))
	}
	pf.fail = false
	w.tick(t)
	if g := w.e.Call(t, w.ownerA, "GET", "/v1/admin/exports/"+r.Str("uuid"), "", nil); g.Str("status") != "completed" {
		t.Fatalf("status %s", g.Str("status"))
	}
	if n := w.e.Count(t, `SELECT count(*) FROM tenant_exports WHERE tenant_id = $1 AND kind = 'on_demand'`, w.e.A.ID); n != 1 {
		t.Fatalf("retries made %d exports", n)
	}
}

func TestExportTooLargeFailsWithACodeAndLeavesNoObject(t *testing.T) {
	w := newExportWorld(t)
	w.e.Backup.MaxExportRows = 1
	r := w.request(t, "export-key-0009")
	res, err := w.e.Backup.ExportTick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// A build that failed for good is a failure, not a built export: the on demand one and both nightly ones.
	if res.Built != 0 || res.Failed != 3 {
		t.Fatalf("tick must count the failed builds as failed: %+v", res)
	}
	g := w.e.Call(t, w.ownerA, "GET", "/v1/admin/exports/"+r.Str("uuid"), "", nil)
	if g.Str("status") != "failed" || g.Str("failure_code") != "too_large" {
		t.Fatalf("export: %v", g.Body)
	}
	if keys, _ := w.e.BackupStore.List(context.Background(), "exports/"+w.e.A.UUID+"/"); len(keys) != 0 {
		t.Fatalf("objects: %v", keys)
	}
	if strings.Contains(w.e.BackupLog.String(), w.phoneA) {
		t.Fatal("the log holds customer data")
	}
}

// TestEveryTenantTableIsExportedOrExcluded makes a new table decide: a table with a tenant_id column must be in
// ExportTables or in ExportExcluded with a reason, so a new kind of tenant data is never silently left out of the
// export, and a credential table is never silently put into it.
func TestEveryTenantTableIsExportedOrExcluded(t *testing.T) {
	e := New(t)
	rows, err := e.DB.Admin.Query(context.Background(), `
		SELECT c.table_name FROM information_schema.columns c
		JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name AND t.table_type = 'BASE TABLE'
		WHERE c.table_schema = 'public' AND c.column_name = 'tenant_id' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	exported := map[string]bool{}
	for _, x := range backup.ExportTables {
		exported[x.Name] = true
		if _, both := backup.ExportExcluded[x.Name]; both {
			t.Errorf("%s is both exported and excluded", x.Name)
		}
	}
	seen := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		seen[name] = true
		if _, ok := backup.ExportExcluded[name]; !exported[name] && !ok {
			t.Errorf("table %s has a tenant_id but is neither in ExportTables nor in ExportExcluded: decide whether the tenant gets it", name)
		}
	}
	for name := range exported {
		if !seen[name] {
			t.Errorf("ExportTables lists %s, which has no tenant_id column", name)
		}
	}
}

// TestExportColumnsNeverLookLikeCredentials fails when an exported table has a column that looks like a credential
// and the table does not deny it: the export would drop it silently, which hides a design mistake.
func TestExportColumnsNeverLookLikeCredentials(t *testing.T) {
	e := New(t)
	for _, x := range backup.ExportTables {
		rows, err := e.DB.Admin.Query(context.Background(), `SELECT column_name FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1`, x.Name)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for rows.Next() {
			var col string
			if err := rows.Scan(&col); err != nil {
				t.Fatal(err)
			}
			n++
			if backup.LooksSensitive(col) {
				denied := false
				for _, d := range x.Deny {
					denied = denied || d == col
				}
				if !denied {
					t.Errorf("%s.%s looks like a credential: add it to Deny (or rename the column)", x.Name, col)
				}
			}
		}
		rows.Close()
		if n == 0 {
			t.Errorf("table %s does not exist", x.Name)
		}
	}
}

func mapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

func TestExportRequestsAreCappedPerTenantUntilTheWorkerCatchesUp(t *testing.T) {
	w := newExportWorld(t)
	for i := 0; i < backup.DefaultMaxPending; i++ {
		if r := w.request(t, "cap-key-000"+string(rune('1'+i))); r.Status != 202 {
			t.Fatalf("request %d: %d %v", i, r.Status, r.Body)
		}
	}
	r := w.request(t, "cap-key-0009")
	if r.Status != 429 || r.ErrCode() != "too_many_pending" {
		t.Fatalf("over the cap: %d %v", r.Status, r.Body)
	}
	// A retry of a request that was accepted still answers with it, and tenant B has a cap of its own.
	if r := w.request(t, "cap-key-0001"); r.Status != 200 {
		t.Fatalf("replay at the cap: %d", r.Status)
	}
	if r := w.e.Call(t, w.ownerB, "POST", "/v1/admin/exports", "cap-key-0009", nil); r.Status != 202 {
		t.Fatalf("tenant B is held back by tenant A: %d", r.Status)
	}
	if n := w.e.Count(t, `SELECT count(*) FROM tenant_exports WHERE tenant_id = $1 AND kind = 'on_demand'`, w.e.A.ID); n != backup.DefaultMaxPending {
		t.Fatalf("%d exports", n)
	}
	w.tick(t)
	if r := w.request(t, "cap-key-0009"); r.Status != 202 {
		t.Fatalf("after the worker caught up: %d %v", r.Status, r.Body)
	}
}

func TestExportNeverHoldsInternalIdsAndRowsJoinByUUID(t *testing.T) {
	w := newExportWorld(t)
	_, url := w.built(t, "export-key-0010")
	status, body := w.download(t, w.e.A, url)
	if status != 200 {
		t.Fatalf("download: %d", status)
	}
	files := unzip(t, body)
	for name, raw := range files {
		if name == "manifest.json" {
			continue
		}
		var rows []map[string]any
		if err := json.Unmarshal([]byte(raw), &rows); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, row := range rows {
			for k, v := range row {
				if _, num := v.(float64); num && (k == "id" || strings.HasSuffix(k, "_id")) {
					t.Fatalf("%s holds the internal id %s=%v", name, k, v)
				}
			}
		}
	}
	var wallets []map[string]any
	if err := json.Unmarshal([]byte(files["tables/wallets.json"]), &wallets); err != nil || len(wallets) == 0 {
		t.Fatalf("wallets: %v %v", wallets, err)
	}
	for _, row := range wallets {
		if row["customer_uuid"] != w.custA.UUID {
			t.Fatalf("a wallet must name its customer by uuid: %v", row)
		}
	}
}
