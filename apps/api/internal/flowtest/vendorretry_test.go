package flowtest

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy"
)

const vendorOrders = "/v1/admin/vendor-orders"

// failedWorld is a shop with an owner and one sale the vendor has refused.
func failedWorld(t *testing.T) (w *vendorWorld, owner Session, path string) {
	t.Helper()
	w = newVendorWorld(t)
	w.configure(t, w.e.A, "key-a", w.secret)
	owner = w.e.Staff(t, w.e.A, "o@a.test", "owner")
	w.sell(t)
	w.refuse(t)
	items := w.list(t, owner)
	if len(items) != 1 {
		t.Fatalf("%d orders", len(items))
	}
	return w, owner, vendorOrders + "/" + items[0]["uuid"].(string) + "/retry"
}

// FailedVendorOrder is failedWorld for the tests of platform users, which sit in the external test package. It returns
// the path that sends the order again.
func FailedVendorOrder(t *testing.T) (e *Env, retryPath string) {
	t.Helper()
	w, _, path := failedWorld(t)
	return w.e, path
}

// refuse has the vendor refuse the one order that is due.
func (w *vendorWorld) refuse(t *testing.T) {
	t.Helper()
	w.v.set(func() { w.v.status = http.StatusBadRequest })
	if r := w.tick(t); r.Failed != 1 {
		t.Fatalf("refusal: %+v", r)
	}
	w.v.set(func() { w.v.status = 0 })
}

func (w *vendorWorld) list(t *testing.T, s Session) []map[string]any {
	t.Helper()
	r := w.e.Call(t, s, "GET", vendorOrders, "", nil)
	if r.Status != http.StatusOK {
		t.Fatalf("list: %d %v", r.Status, r.Body)
	}
	return maps(r.Body["items"])
}

func maps(v any) (out []map[string]any) {
	for _, x := range v.([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

// notices are the messages that told an owner an order failed, by address.
func (w *vendorWorld) notices(t *testing.T) map[string]int {
	t.Helper()
	w.e.Events.Settle(t)
	out := map[string]int{}
	for _, m := range w.e.Notify.Messages {
		if m.Kind == "vendor_order_failed" {
			out[m.To.Email]++
		}
	}
	return out
}

func TestVendorOrderRetryOfAFailedOrderIsConfirmedOnce(t *testing.T) {
	w, owner, path := failedWorld(t)
	accountant := w.e.Staff(t, w.e.A, "acc@a.test", "accountant")
	items := w.list(t, accountant)
	o := items[0]
	var sale string
	if err := w.e.DB.Admin.QueryRow(context.Background(), `SELECT uuid::text FROM transactions`).Scan(&sale); err != nil {
		t.Fatal(err)
	}
	if o["transaction_uuid"] != sale || o["status"] != "failed" || o["error_code"] != "vendor_refused" || o["metal"] != "gold" ||
		o["attempts"] != float64(1) || o["quantity_mg"].(float64) <= 0 || o["created_at"] == "" {
		t.Fatalf("%+v", o)
	}
	raw, _ := json.Marshal(o)
	for _, secret := range []string{"9876530001", w.cust.UUID, "status 400", "test"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("the list shows %q: %s", secret, raw)
		}
	}

	key := Key("retry")
	for i := 0; i < 2; i++ { // the same retry sent again changes nothing
		r := w.e.Call(t, owner, "POST", path, key, nil)
		if r.Status != http.StatusOK || r.Str("status") != "pending" || r.Str("error_code") != "" {
			t.Fatalf("retry %d: %d %v", i, r.Status, r.Body)
		}
	}
	if r := w.tick(t); r.Confirmed != 1 {
		t.Fatalf("after the retry: %+v", r)
	}
	if r := w.tick(t); r != (vendorbuy.TickResult{}) {
		t.Fatalf("sent again: %+v", r)
	}
	// The key towards the vendor is still the sale's, so the order there is one.
	if n := w.e.Count(t, `SELECT count(*) FROM vendor_orders WHERE status = 'confirmed' AND vendor_ref = 'vo-sale:' || $1`, sale); n != 1 {
		t.Fatal("not confirmed under the sale's key")
	}
	if _, orders := w.v.count(); orders != 1 {
		t.Fatalf("%d orders at the vendor", orders)
	}
	if w.audits(t, "vendor_order_retried") != 1 || w.e.Count(t, `SELECT count(*) FROM audit_logs a JOIN staff_users s ON s.id = a.actor_id
		WHERE a.action = 'vendor_order_retried' AND s.uuid = $1::uuid AND a.detail->>'transaction' = $2`, owner.UUID, sale) != 1 {
		t.Fatal("the retry is not audited once, with who and which sale")
	}
	if len(w.list(t, owner)) != 0 {
		t.Fatal("a bought order is still listed")
	}
	// A replay after the order is bought answers it as it is.
	if r := w.e.Call(t, owner, "POST", path, key, nil); r.Status != http.StatusOK || r.Str("status") != "confirmed" {
		t.Fatalf("replay: %d %v", r.Status, r.Body)
	}
}

func TestVendorOrderTwoRetriesAtOnceSendOneOrder(t *testing.T) {
	w, owner, path := failedWorld(t)
	var wg sync.WaitGroup
	got := make([]Resp, 8)
	errs := make([]error, 8)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], errs[i] = w.e.TryCall(owner, "POST", path, Key("retry"), nil)
		}()
	}
	wg.Wait()
	taken := 0
	for i, r := range got {
		switch {
		case errs[i] != nil:
			t.Fatal(errs[i])
		case r.Status == http.StatusOK:
			taken++
		case r.Status != http.StatusConflict || r.ErrCode() != "vendor_order_not_failed":
			t.Fatalf("%d %v", r.Status, r.Body)
		}
	}
	if taken != 1 || w.audits(t, "vendor_order_retried") != 1 {
		t.Fatalf("%d retries taken, %d audit rows", taken, w.audits(t, "vendor_order_retried"))
	}
	before, _ := w.v.count()
	if r := w.tick(t); r.Confirmed != 1 {
		t.Fatalf("tick: %+v", r)
	}
	w.tick(t)
	if calls, orders := w.v.count(); calls != before+1 || orders != 1 {
		t.Fatalf("calls %d after %d, orders %d", calls, before, orders)
	}
}

// Both retries have read the order before either may change it, the worst order two clicks can arrive in.
func TestVendorOrderRetriesThatMeetAtTheRowTakeOneOrder(t *testing.T) {
	w, owner, path := failedWorld(t)
	ctx := context.Background()
	hold, err := w.e.DB.Admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Rollback(ctx) }()
	if _, err := hold.Exec(ctx, `SELECT 1 FROM vendor_orders FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	got := make(chan Resp, 2)
	for i := 0; i < 2; i++ {
		go func() {
			r, err := w.e.TryCall(owner, "POST", path, Key("retry"), nil)
			if err != nil {
				t.Error(err)
			}
			got <- r
		}()
	}
	waiting := 0
	for end := time.Now().Add(10 * time.Second); waiting < 2 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		waiting = w.e.Count(t, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`)
	}
	if waiting != 2 {
		t.Fatalf("%d requests wait for the order", waiting)
	}
	if err := hold.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	a, b := <-got, <-got
	if a.Status+b.Status != http.StatusOK+http.StatusConflict || w.audits(t, "vendor_order_retried") != 1 {
		t.Fatalf("%d and %d, %d audit rows", a.Status, b.Status, w.audits(t, "vendor_order_retried"))
	}
}

func TestVendorOrderOnlyAFailedOrderIsRetried(t *testing.T) {
	w := newVendorWorld(t)
	w.configure(t, w.e.A, "key-a", w.secret)
	owner := w.e.Staff(t, w.e.A, "o@a.test", "owner")
	w.sell(t)
	path := vendorOrders + "/" + w.list(t, owner)[0]["uuid"].(string) + "/retry"
	refused := func(state string) {
		t.Helper()
		if r := w.e.Call(t, owner, "POST", path, Key("retry"), nil); r.Status != http.StatusConflict || r.ErrCode() != "vendor_order_not_failed" {
			t.Fatalf("%s: %d %v", state, r.Status, r.Body)
		}
	}
	refused("waiting")
	w.tick(t)
	refused("confirmed")
	w.want(t, "confirmed", 1)
	if w.audits(t, "vendor_order_retried") != 0 {
		t.Fatal("a refused retry was audited as one")
	}
	if r := w.e.Call(t, owner, "POST", path, "", nil); r.Status != http.StatusBadRequest || r.ErrCode() != "idempotency_key_required" {
		t.Fatalf("no key: %d %v", r.Status, r.Body)
	}
	for _, id := range []string{"00000000-0000-0000-0000-000000000000", "nonsense"} {
		if r := w.e.Call(t, owner, "POST", vendorOrders+"/"+id+"/retry", Key("retry"), nil); r.Status != http.StatusNotFound {
			t.Fatalf("%s: %d %v", id, r.Status, r.Body)
		}
	}
}

func TestVendorOrdersOfAnotherShopAreNeverSeen(t *testing.T) {
	w, _, path := failedWorld(t)
	ownerB := w.e.Staff(t, w.e.B, "o@b.test", "owner")
	r := w.e.Call(t, ownerB, "GET", vendorOrders, "", nil)
	counts := r.Body["counts"].(map[string]any)
	if r.Status != http.StatusOK || len(r.Body["items"].([]any)) != 0 || counts["failed"] != float64(0) {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	if r := w.e.Call(t, ownerB, "POST", path, Key("retry"), nil); r.Status != http.StatusNotFound {
		t.Fatalf("retry across shops: %d %v", r.Status, r.Body)
	}
	w.want(t, "failed", 1)

	// A cursor taken from another shop's list gives nothing away either.
	id := strings.Split(strings.TrimPrefix(path, vendorOrders+"/"), "/")[0]
	w.configure(t, w.e.B, "key-b", "vendor-secret-b")
	w.sellAtB(t)
	if r := w.e.Call(t, ownerB, "GET", vendorOrders+"?cursor="+id, "", nil); r.Status != http.StatusOK || len(r.Body["items"].([]any)) != 0 {
		t.Fatalf("foreign cursor: %d %v", r.Status, r.Body)
	}
}

func TestVendorOrderRoles(t *testing.T) {
	w, _, path := failedWorld(t)
	accountant := w.e.Staff(t, w.e.A, "acc@a.test", "accountant")
	for name, s := range map[string]Session{"counter staff": w.staff, "customer": w.cust} {
		if r := w.e.Call(t, s, "GET", vendorOrders, "", nil); r.Status != http.StatusForbidden {
			t.Fatalf("%s reads: %d %v", name, r.Status, r.Body)
		}
	}
	for name, s := range map[string]Session{"accountant": accountant, "counter staff": w.staff, "customer": w.cust} {
		if r := w.e.Call(t, s, "POST", path, Key("retry"), nil); r.Status != http.StatusForbidden {
			t.Fatalf("%s retries: %d %v", name, r.Status, r.Body)
		}
	}
	if r := w.e.CallTenant(t, w.e.A, "", "GET", vendorOrders, "", nil); r.Status != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", r.Status)
	}
	w.want(t, "failed", 1)
}

func TestVendorOrderListPagesAndCounts(t *testing.T) {
	w := newVendorWorld(t)
	owner := w.e.Staff(t, w.e.A, "o@a.test", "owner")
	for i := 0; i < 3; i++ {
		w.sell(t)
		w.e.Clock.Advance(time.Second)
	}
	// Without a credential the orders wait.
	w.tick(t)
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < 2; page++ {
		r := w.e.Call(t, owner, "GET", vendorOrders+"?limit=2&cursor="+cursor, "", nil)
		counts := r.Body["counts"].(map[string]any)
		if r.Status != http.StatusOK || counts["waiting"] != float64(3) || counts["failed"] != float64(0) {
			t.Fatalf("%d %v", r.Status, r.Body)
		}
		for _, o := range maps(r.Body["items"]) {
			if o["status"] != "pending" || o["error_code"] != "no_credential" {
				t.Fatalf("%+v", o)
			}
			seen[o["uuid"].(string)] = true
		}
		cursor = r.Str("next_cursor")
	}
	if len(seen) != 3 || cursor != "" {
		t.Fatalf("%d orders seen, cursor %q", len(seen), cursor)
	}
	for _, q := range []string{"?limit=0", "?limit=101", "?limit=x", "?cursor=nonsense"} {
		if r := w.e.Call(t, owner, "GET", vendorOrders+q, "", nil); r.Status != http.StatusBadRequest {
			t.Fatalf("%s: %d %v", q, r.Status, r.Body)
		}
	}
}

func TestVendorOrderErrorCodesAreSafeWords(t *testing.T) {
	w := newVendorWorld(t)
	w.configure(t, w.e.A, "key-a", w.secret)
	owner := w.e.Staff(t, w.e.A, "o@a.test", "owner")
	w.sell(t)
	want := func(code string) {
		t.Helper()
		w.tick(t)
		if got := w.list(t, owner)[0]["error_code"]; got != code {
			t.Fatalf("error_code %v, want %s", got, code)
		}
		w.e.Clock.Advance(time.Hour)
	}
	for _, x := range []struct {
		status int
		code   string
	}{{http.StatusForbidden, "credential_refused"}, {http.StatusUnauthorized, "credential_refused"},
		{http.StatusServiceUnavailable, "no_rate"}, {http.StatusInternalServerError, "vendor_error"}} {
		w.v.set(func() { w.v.status = x.status })
		want(x.code)
	}
	url := w.svc.BaseURL
	w.svc.BaseURL = "http://127.0.0.1:1"
	want("vendor_unreachable")
	w.svc.BaseURL = ""
	want("platform_not_set")
	w.svc.BaseURL = url
}

func TestVendorOrderOwnersAreToldOnceEachTimeItFails(t *testing.T) {
	w := newVendorWorld(t)
	w.configure(t, w.e.A, "key-a", w.secret)
	owner := w.e.Staff(t, w.e.A, "o@a.test", "owner")
	w.e.Staff(t, w.e.A, "o2@a.test", "owner")
	w.e.Staff(t, w.e.A, "gone@a.test", "owner")
	w.e.Staff(t, w.e.A, "acc@a.test", "accountant")
	w.e.Staff(t, w.e.B, "o@b.test", "owner")
	if _, err := w.e.DB.Admin.Exec(context.Background(), `UPDATE staff_users SET active = false WHERE email = 'gone@a.test'`); err != nil {
		t.Fatal(err)
	}
	w.sell(t)
	// Waiting is not failing.
	w.v.set(func() { w.v.status = http.StatusServiceUnavailable })
	w.tick(t)
	if n := w.notices(t); len(n) != 0 {
		t.Fatalf("told while waiting: %v", n)
	}
	w.e.Clock.Advance(time.Hour)
	w.refuse(t)
	w.tick(t)
	if n := w.notices(t); len(n) != 2 || n["o@a.test"] != 1 || n["o2@a.test"] != 1 {
		t.Fatalf("notices: %v", n)
	}
	var msg notify.Message
	for _, m := range w.e.Notify.Messages {
		if m.Kind == "vendor_order_failed" {
			msg = m
		}
	}
	var sale string
	if err := w.e.DB.Admin.QueryRow(context.Background(), `SELECT uuid::text FROM transactions`).Scan(&sale); err != nil {
		t.Fatal(err)
	}
	if msg.FromName != "Shop A" || !strings.Contains(msg.Text, sale) || !strings.Contains(msg.Text, " g of gold") ||
		strings.Contains(msg.Text, "9876530001") || strings.Contains(msg.Text, "status 400") {
		t.Fatalf("message: %+v", msg)
	}
	// The retried order is refused again: it failed again, so they are told again.
	key := Key("retry")
	path := vendorOrders + "/" + w.list(t, owner)[0]["uuid"].(string) + "/retry"
	if r := w.e.Call(t, owner, "POST", path, key, nil); r.Status != http.StatusOK {
		t.Fatalf("retry: %d %v", r.Status, r.Body)
	}
	w.refuse(t)
	if n := w.notices(t); n["o@a.test"] != 2 || n["o2@a.test"] != 2 {
		t.Fatalf("notices after the second failure: %v", n)
	}
	// The old retry sent again does not send the order again.
	if r := w.e.Call(t, owner, "POST", path, key, nil); r.Status != http.StatusOK || r.Str("status") != "failed" {
		t.Fatalf("replay of the last retry: %d %v", r.Status, r.Body)
	}
	w.want(t, "failed", 1)
}

// retryVendorOrderRoute puts a refused vendor order back in the queue. However often it is sent, one retry is taken.
var retryVendorOrderRoute = moneyRoute{
	route: "POST /v1/admin/vendor-orders/:uuid/retry", replayStatuses: []int{200},
	setup: func(t *testing.T, e *Env) scenario {
		ownerA, ownerB := staffSessions(t, e)
		cust := e.Customer(t, e.A, "9876520009")
		e.Fund(t, ownerA, cust, "gold", 600_000)
		var id string
		if err := e.DB.Admin.QueryRow(context.Background(),
			`UPDATE vendor_orders SET status = 'failed', attempts = 1 RETURNING uuid::text`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		path, key := vendorOrders+"/"+id+"/retry", Key("retry")
		return scenario{
			call: func(other bool) (Resp, error) {
				if other {
					return e.TryCall(ownerB, "POST", path, key, nil)
				}
				return e.TryCall(ownerA, "POST", path, key, nil)
			},
			ids: []string{"uuid"}, rows: `SELECT count(*) FROM audit_logs WHERE action = 'vendor_order_retried'`, wantRows: 1,
		}
	},
}
