package flowtest

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy"
)

// fakeVendor stands in for services/vendor: it checks the signature and keeps one order per tenant key.
type fakeVendor struct {
	mu      sync.Mutex
	srv     *httptest.Server
	secrets map[string]string // key id to secret
	orders  map[string]string // key id + idempotency key to request body
	calls   int
	// status, when set, is answered instead of placing the order. lose places the order and then answers 500.
	status int
	lose   bool
	onCall func()
	// stall runs before the call is handled, outside the lock, so that one call can be slow while others go on.
	stall func(keyID string)
}

func newFakeVendor(t *testing.T) *fakeVendor {
	v := &fakeVendor{secrets: map[string]string{}, orders: map[string]string{}}
	v.srv = httptest.NewServer(v)
	t.Cleanup(v.srv.Close)
	return v
}

func (v *fakeVendor) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	v.mu.Lock()
	stall := v.stall
	v.mu.Unlock()
	if stall != nil {
		stall(r.Header.Get("X-Vendor-Key"))
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.calls++
	if v.onCall != nil {
		v.onCall()
	}
	body, _ := io.ReadAll(r.Body)
	key := r.Header.Get("X-Vendor-Key")
	sum := sha256.Sum256(body)
	m := hmac.New(sha256.New, []byte(v.secrets[key]))
	m.Write([]byte(strings.Join([]string{"VENDOR-HMAC-SHA256", r.Header.Get("X-Vendor-Timestamp"), r.Method, r.URL.EscapedPath(), "", hex.EncodeToString(sum[:])}, "\n")))
	if v.secrets[key] == "" || r.Header.Get("X-Vendor-Signature") != hex.EncodeToString(m.Sum(nil)) || r.URL.Path != "/v1/orders" {
		rw.WriteHeader(http.StatusUnauthorized)
		return
	}
	if v.status != 0 {
		rw.WriteHeader(v.status)
		_, _ = rw.Write([]byte(`{"error":"test"}`))
		return
	}
	id := key + "|" + r.Header.Get("Idempotency-Key")
	prev, seen := v.orders[id]
	if seen && prev != string(body) {
		rw.WriteHeader(http.StatusUnprocessableEntity)
		return
	}
	v.orders[id] = string(body)
	if v.lose {
		rw.WriteHeader(http.StatusInternalServerError)
		return
	}
	var in struct {
		Metal      string `json:"metal"`
		QuantityMg int64  `json:"quantity_mg"`
	}
	_ = json.Unmarshal(body, &in)
	rw.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(rw).Encode(map[string]any{"order_id": "vo-" + r.Header.Get("Idempotency-Key"), "metal": in.Metal,
		"quantity_mg": in.QuantityMg, "rate_paise_g": 590_000, "amount_paise": in.QuantityMg * 590})
}

func (v *fakeVendor) count() (calls, orders int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.calls, len(v.orders)
}

func (v *fakeVendor) set(f func()) { v.mu.Lock(); defer v.mu.Unlock(); f() }

// vendorWorld is a sale at the counter waiting to be bought from the fake vendor.
type vendorWorld struct {
	e      *Env
	v      *fakeVendor
	svc    *vendorbuy.Service
	log    *bytes.Buffer
	staff  Session
	cust   Session
	secret string
}

func newVendorWorld(t *testing.T) *vendorWorld {
	t.Helper()
	e := New(t)
	w := &vendorWorld{e: e, v: newFakeVendor(t), log: &bytes.Buffer{}, secret: "vendor-secret-a"}
	w.svc = &vendorbuy.Service{DB: e.DB.App, Creds: e.ProviderConfigs, BaseURL: w.v.srv.URL, Now: e.Clock.Now,
		Log: slog.New(slog.NewTextHandler(w.log, nil)), Backoff: func(int) time.Duration { return time.Minute },
		Owners: auth.Owners{}, Bus: e.Events.Bus}
	vendorbuy.FailedMailer{DB: e.DB.App, Owners: auth.Owners{}, Shops: tenancy.PGStore{Pool: e.DB.App},
		Providers: []notify.Provider{e.Notify}, Log: Quiet}.Register(e.Events.Consumer)
	w.staff = e.Staff(t, e.A, "v@a.test", "counter_staff")
	w.cust = e.Customer(t, e.A, "9876530001")
	return w
}

func (w *vendorWorld) configure(t *testing.T, tn testutil.Tenant, keyID, secret string) {
	t.Helper()
	w.v.set(func() { w.v.secrets[keyID] = secret })
	if _, err := w.e.ProviderConfigs.Set(w.e.Ctx(tn), tenantconfig.Actor{IP: "10.0.0.9"}, tenantconfig.KindVendor, "vendor_platform",
		tenantconfig.Creds{"key_id": keyID, "secret": secret}); err != nil {
		t.Fatal(err)
	}
}

func (w *vendorWorld) sell(t *testing.T) int64 {
	t.Helper()
	return w.e.Fund(t, w.staff, w.cust, "gold", 600_000)
}

func (w *vendorWorld) tick(t *testing.T) vendorbuy.TickResult {
	t.Helper()
	r, err := w.svc.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (w *vendorWorld) want(t *testing.T, status string, n int) {
	t.Helper()
	if got := w.e.Count(t, `SELECT count(*) FROM vendor_orders WHERE status = $1::vendor_order_status_t`, status); got != n {
		t.Fatalf("%d %s vendor orders, want %d", got, status, n)
	}
}

func (w *vendorWorld) audits(t *testing.T, action string) int {
	t.Helper()
	return w.e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = $1`, action)
}

func TestVendorBuyCounterSaleIsBoughtOnce(t *testing.T) {
	w := newVendorWorld(t)
	w.configure(t, w.e.A, "key-a", w.secret)
	qty := w.sell(t)
	w.want(t, "pending", 1)
	if calls, _ := w.v.count(); calls != 0 {
		t.Fatal("the sale itself must not call the vendor")
	}
	if r := w.tick(t); r.Confirmed != 1 {
		t.Fatalf("tick: %+v", r)
	}
	if r := w.tick(t); r != (vendorbuy.TickResult{}) {
		t.Fatalf("second tick: %+v", r)
	}
	if calls, orders := w.v.count(); calls != 1 || orders != 1 {
		t.Fatalf("calls %d orders %d", calls, orders)
	}
	if n := w.e.Count(t, `SELECT count(*) FROM vendor_orders o JOIN transactions t ON t.id = o.transaction_id
		WHERE o.status = 'confirmed' AND o.transaction_uuid = t.uuid AND o.quantity_mg = $1 AND o.vendor_rate_paise_g = 590000
		AND o.vendor_ref = 'vo-sale:' || t.uuid::text AND o.vendor_amount_paise > 0`, qty); n != 1 {
		t.Fatalf("confirmed row is wrong: %d", n)
	}
	if w.audits(t, "vendor_order_confirmed") != 1 {
		t.Fatal("no audit row")
	}
	if strings.Contains(w.log.String(), w.secret) || w.e.Count(t, `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%' || $1 || '%'`, w.secret) != 0 {
		t.Fatal("the vendor secret leaked")
	}
}

func TestVendorBuyFixedPriceAndRolledBackSalesQueueNothing(t *testing.T) {
	w := newVendorWorld(t)
	// A dynamic sale whose database transaction rolls back leaves no order.
	ctx := w.e.Ctx(w.e.A)
	w.sell(t)
	boom := errors.New("boom")
	err := w.e.DB.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var cust, quote int64
		if err := tx.QueryRow(ctx, `SELECT customer_id, quote_id FROM transactions LIMIT 1`).Scan(&cust, &quote); err != nil {
			return err
		}
		if _, err := ledger.Post(ctx, tx, ledger.Posting{CustomerID: cust, Metal: "gold", Type: ledger.TypeBuyOnline, PaymentMode: "online",
			QuoteID: quote, QuantityMg: 5, ValuePaise: 5, PaidPaise: 5, RatePaiseG: 5, IP: "10.0.0.1", IdempotencyKey: "rolled-back", Now: w.e.Clock.Now()}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	w.want(t, "pending", 1)

	if _, err := w.e.DB.Admin.Exec(context.Background(),
		`UPDATE pricing_settings SET price_mode = 'fixed', fixed_rate_paise_g = 600000 WHERE tenant_id = $1`, w.e.A.ID); err != nil {
		t.Fatal(err)
	}
	w.sell(t)
	if n := w.e.Count(t, `SELECT count(*) FROM vendor_orders`); n != 1 {
		t.Fatalf("%d orders: a fixed price sale must queue none", n)
	}
}

func TestVendorBuyOnlinePurchaseIsQueuedOnce(t *testing.T) {
	p := newPurchaseWorld(t)
	o := p.open(t)
	if n := p.e.Count(t, `SELECT count(*) FROM vendor_orders`); n != 0 {
		t.Fatalf("%d orders before payment", n)
	}
	body := rzpEvent("payment.captured", payment("pay_v", o.Str("order_id"), purchaseAmount, p.e.Clock.Now()))
	p.mustWebhook(t, body)
	p.mustWebhook(t, body)
	if n := p.e.Count(t, `SELECT count(*) FROM vendor_orders WHERE status = 'pending' AND quantity_mg = $1`, o.Int("quantity_mg")); n != 1 {
		t.Fatalf("%d orders for one paid purchase", n)
	}
}

func TestVendorBuyRetriesWithTheSameKeyAndShowsTheDelay(t *testing.T) {
	w := newVendorWorld(t)
	w.configure(t, w.e.A, "key-a", w.secret)
	w.sell(t)
	// The vendor places the order but the answer is lost, again and again.
	w.v.set(func() { w.v.lose = true })
	for i := 1; i <= 6; i++ {
		if r := w.tick(t); r.Waiting != 1 {
			t.Fatalf("try %d: %+v", i, r)
		}
		if r := w.tick(t); r != (vendorbuy.TickResult{}) {
			t.Fatalf("try %d: retried before the backoff: %+v", i, r)
		}
		w.e.Clock.Advance(time.Minute)
	}
	if w.audits(t, "vendor_order_delayed") != 1 || !strings.Contains(w.log.String(), "ALERT vendor purchase delayed") {
		t.Fatalf("a delay must be audited once and alerted: %d\n%s", w.audits(t, "vendor_order_delayed"), w.log.String())
	}
	w.v.set(func() { w.v.lose = false })
	if r := w.tick(t); r.Confirmed != 1 {
		t.Fatalf("recovery: %+v", r)
	}
	if calls, orders := w.v.count(); calls != 7 || orders != 1 {
		t.Fatalf("calls %d, vendor orders %d: a retry must not buy twice", calls, orders)
	}
}

func TestVendorBuyMissingCredentialWaitsAndRefusalFails(t *testing.T) {
	w := newVendorWorld(t)
	w.sell(t)
	// Another shop's credential is never borrowed.
	w.configure(t, w.e.B, "key-b", "vendor-secret-b")
	if r := w.tick(t); r.Waiting != 1 {
		t.Fatalf("no credential: %+v", r)
	}
	if calls, _ := w.v.count(); calls != 0 {
		t.Fatal("called the vendor without the shop's credential")
	}
	w.want(t, "pending", 1)

	w.configure(t, w.e.A, "key-a", w.secret)
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusForbidden, http.StatusTooManyRequests} {
		w.v.set(func() { w.v.status = status })
		w.e.Clock.Advance(time.Minute)
		if r := w.tick(t); r.Waiting != 1 {
			t.Fatalf("status %d must be retried: %+v", status, r)
		}
	}
	w.v.set(func() { w.v.status = http.StatusUnprocessableEntity })
	w.e.Clock.Advance(time.Minute)
	if r := w.tick(t); r.Failed != 1 {
		t.Fatalf("refusal: %+v", r)
	}
	w.want(t, "failed", 1)
	if w.audits(t, "vendor_order_failed") != 1 || !strings.Contains(w.log.String(), "ALERT vendor purchase failed") {
		t.Fatal("a failed order must be audited and alerted")
	}
	w.e.Clock.Advance(time.Hour)
	if r := w.tick(t); r != (vendorbuy.TickResult{}) {
		t.Fatalf("a failed order is not sent again: %+v", r)
	}
}

func TestVendorBuyConcurrentWorkersAndNoOpenTransaction(t *testing.T) {
	w := newVendorWorld(t)
	w.configure(t, w.e.A, "key-a", w.secret)
	w.sell(t)
	idle := -1
	w.v.set(func() {
		w.v.onCall = func() {
			// The other workers' own short transactions end; one held around this call would not.
			for end := time.Now().Add(2 * time.Second); idle != 0 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				_ = w.e.DB.Admin.QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity
					WHERE datname = current_database() AND state LIKE 'idle in transaction%'`).Scan(&idle)
			}
		}
	})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := w.svc.Tick(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if calls, _ := w.v.count(); calls != 1 {
		t.Fatalf("%d calls from concurrent workers", calls)
	}
	if idle != 0 {
		t.Fatalf("%d open transactions while calling the vendor", idle)
	}
	w.want(t, "confirmed", 1)

	// What was bought cannot be changed or deleted by the application.
	err := w.e.DB.App.WithTenantTx(w.e.Ctx(w.e.A), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE vendor_orders SET status = 'pending'`)
		return err
	})
	if err == nil {
		t.Fatal("a confirmed order was changed")
	}
}

// sellAtB sells at the second shop.
func (w *vendorWorld) sellAtB(t *testing.T) {
	t.Helper()
	staff := w.e.Staff(t, w.e.B, "v@b.test", "counter_staff")
	w.e.Fund(t, staff, w.e.Customer(t, w.e.B, "9876530002"), "gold", 600_000)
}

func TestVendorBuyStalledCallDoesNotBlockOtherShops(t *testing.T) {
	w := newVendorWorld(t)
	w.configure(t, w.e.A, "key-a", w.secret)
	w.configure(t, w.e.B, "key-b", "vendor-secret-b")
	w.sell(t)
	w.sellAtB(t)
	release := make(chan struct{})
	w.v.set(func() {
		w.v.stall = func(key string) {
			if key == "key-a" {
				<-release
			}
		}
	})
	done := make(chan vendorbuy.TickResult, 1)
	go func() {
		r, err := w.svc.Tick(context.Background())
		if err != nil {
			t.Error(err)
		}
		done <- r
	}()
	bought := func() int {
		return w.e.Count(t, `SELECT count(*) FROM vendor_orders WHERE status = 'confirmed' AND tenant_id = $1`, w.e.B.ID)
	}
	for end := time.Now().Add(5 * time.Second); bought() == 0 && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	n := bought()
	close(release)
	r := <-done
	if n != 1 || r.Confirmed != 2 {
		t.Fatalf("%d bought for the other shop while one call stalled, tick %+v", n, r)
	}
}

func TestVendorBuyTickStopsStartingOrdersAfterItsBudget(t *testing.T) {
	w := newVendorWorld(t)
	w.configure(t, w.e.A, "key-a", w.secret)
	for i := 0; i < 3; i++ {
		w.sell(t)
	}
	w.svc.Workers, w.svc.Budget = 1, 100*time.Millisecond
	w.v.set(func() { w.v.stall = func(string) { time.Sleep(300 * time.Millisecond) } })
	if r := w.tick(t); r.Confirmed != 1 {
		t.Fatalf("tick: %+v", r)
	}
	// The others were not claimed, so the next tick takes them at once.
	w.want(t, "pending", 2)
	w.svc.Budget = 0
	if r := w.tick(t); r.Confirmed != 2 {
		t.Fatalf("next tick: %+v", r)
	}
}

func TestVendorBuyShopsTakeTurns(t *testing.T) {
	w := newVendorWorld(t)
	w.configure(t, w.e.A, "key-a", w.secret)
	w.configure(t, w.e.B, "key-b", "vendor-secret-b")
	for i := 0; i < 3; i++ {
		w.sell(t)
	}
	w.e.Clock.Advance(time.Second)
	w.sellAtB(t)
	var mu sync.Mutex
	var order []string
	w.svc.Workers = 1
	w.v.set(func() {
		w.v.stall = func(key string) {
			mu.Lock()
			defer mu.Unlock()
			order = append(order, key)
		}
	})
	w.tick(t)
	if got := strings.Join(order, " "); got != "key-a key-b key-a key-a" {
		t.Fatalf("order of calls: %s", got)
	}
}

func TestVendorBuyLostDelayAuditIsWrittenLater(t *testing.T) {
	w := newVendorWorld(t)
	w.sell(t)
	admin := func(sql string) {
		t.Helper()
		if _, err := w.e.DB.Admin.Exec(context.Background(), sql); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 4; i++ {
		w.tick(t)
		w.e.Clock.Advance(time.Minute)
	}
	// The fifth try cannot write its audit row.
	admin(`ALTER TABLE audit_logs ADD CONSTRAINT test_refuse CHECK (action <> 'vendor_order_delayed') NOT VALID`)
	if _, err := w.svc.Tick(context.Background()); err == nil {
		t.Fatal("the failed write was not reported")
	}
	admin(`ALTER TABLE audit_logs DROP CONSTRAINT test_refuse`)
	for i := 6; i <= 7; i++ {
		w.e.Clock.Advance(3 * time.Minute) // past the lease the failed try left
		w.tick(t)
	}
	if n := w.audits(t, "vendor_order_delayed"); n != 1 {
		t.Fatalf("%d delay audit rows, want 1", n)
	}
}
