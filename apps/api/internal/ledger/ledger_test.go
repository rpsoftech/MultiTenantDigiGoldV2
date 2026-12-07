package ledger_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

func post(t *testing.T, d *testutil.DB, tn testutil.Tenant, p ledger.Posting) (ledger.Posted, error) {
	t.Helper()
	var out ledger.Posted
	err := d.App.WithTenantTx(db.WithTenantID(context.Background(), tn.ID), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = ledger.Post(ctx, tx, p)
		return err
	})
	return out, err
}

func credit(customer int64, key string, mg int64) ledger.Posting {
	return ledger.Posting{
		CustomerID: customer, Metal: "gold", Type: ledger.TypeBuyCounter, PaymentMode: "counter", QuantityMg: mg,
		ValuePaise: mg * 600, PaidPaise: mg * 600, RatePaiseG: 600_000, IP: "10.0.0.1", IdempotencyKey: key, Now: time.Now().UTC(),
	}
}

func debit(customer int64, key string, mg int64) ledger.Posting {
	p := credit(customer, key, -mg)
	p.Type = ledger.TypeWithdrawal
	p.ValuePaise, p.PaidPaise = mg*600, mg*600
	return p
}

func TestPostValidation(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	bad := map[string]func(p *ledger.Posting){
		"zero quantity":     func(p *ledger.Posting) { p.QuantityMg = 0 },
		"zero value":        func(p *ledger.Posting) { p.ValuePaise = 0 },
		"negative paid":     func(p *ledger.Posting) { p.PaidPaise = -1 },
		"negative discount": func(p *ledger.Posting) { p.DiscountPaise = -1 },
		"no rate":           func(p *ledger.Posting) { p.RatePaiseG = 0 },
		"bad metal":         func(p *ledger.Posting) { p.Metal = "tin" },
		"bad type":          func(p *ledger.Posting) { p.Type = "adjustment" },
		"debit as credit":   func(p *ledger.Posting) { p.QuantityMg = -5 },
		"no key":            func(p *ledger.Posting) { p.IdempotencyKey = "" },
		"no ip":             func(p *ledger.Posting) { p.IP = "" },
		"no time":           func(p *ledger.Posting) { p.Now = time.Time{} },
		"no customer":       func(p *ledger.Posting) { p.CustomerID = 0 },
	}
	for name, mutate := range bad {
		p := credit(cust, "key-"+name, 1000)
		mutate(&p)
		if _, err := post(t, d, tn, p); !errors.Is(err, ledger.ErrBadPosting) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A credit typed as a withdrawal is refused too.
	p := credit(cust, "key-wrong-type", 1000)
	p.Type = ledger.TypeWithdrawal
	if _, err := post(t, d, tn, p); !errors.Is(err, ledger.ErrBadPosting) {
		t.Errorf("credit as withdrawal: %v", err)
	}
	if n := countEntries(t, d); n != 0 {
		t.Fatalf("%d entries from refused postings", n)
	}
}

func countEntries(t *testing.T, d *testutil.DB) int {
	t.Helper()
	var n int
	if err := d.Admin.QueryRow(context.Background(), `SELECT count(*) FROM ledger_entries`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPostNeedsATenant(t *testing.T) {
	d := testutil.NewDB(t)
	err := d.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := ledger.Post(ctx, tx, credit(1, "k1234567", 1000))
		return err
	})
	if !errors.Is(err, db.ErrNoTenant) {
		t.Fatalf("got %v", err)
	}
}

func TestPostCreditDebitAndBalance(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	c, err := post(t, d, tn, credit(cust, "credit-1", 5000))
	if err != nil || c.BalanceMg != 5000 || c.Replayed || c.EntryUUID == "" {
		t.Fatalf("%+v %v", c, err)
	}
	w, err := post(t, d, tn, debit(cust, "debit-01", 2000))
	if err != nil || w.BalanceMg != 3000 {
		t.Fatalf("%+v %v", w, err)
	}
	var qty, value int64
	if err := d.Admin.QueryRow(context.Background(),
		`SELECT quantity_mg, amount_paise FROM ledger_entries WHERE uuid = $1::uuid`, w.EntryUUID).Scan(&qty, &value); err != nil {
		t.Fatal(err)
	}
	if qty != -2000 || value != -1_200_000 {
		t.Fatalf("debit entry %d %d", qty, value)
	}
	// The balance view agrees with the postings.
	var bal int64
	if err := d.Admin.QueryRow(context.Background(), `SELECT balance_mg FROM wallet_balances`).Scan(&bal); err != nil || bal != 3000 {
		t.Fatalf("view %d %v", bal, err)
	}
}

func TestPostInsufficientBalanceWritesNothing(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	if _, err := post(t, d, tn, credit(cust, "credit-1", 1000)); err != nil {
		t.Fatal(err)
	}
	if _, err := post(t, d, tn, debit(cust, "debit-01", 1001)); !errors.Is(err, ledger.ErrInsufficientBalance) {
		t.Fatalf("got %v", err)
	}
	// An exact withdrawal of the whole balance is allowed.
	if p, err := post(t, d, tn, debit(cust, "debit-02", 1000)); err != nil || p.BalanceMg != 0 {
		t.Fatalf("%+v %v", p, err)
	}
	var tx, entries int
	_ = d.Admin.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM transactions), (SELECT count(*) FROM ledger_entries)`).Scan(&tx, &entries)
	if tx != 2 || entries != 2 {
		t.Fatalf("transactions %d entries %d", tx, entries)
	}
}

func TestPostIdempotency(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	other := d.SeedCustomer(t, tn.ID, "9876500002")
	first, err := post(t, d, tn, credit(cust, "same-key", 1000))
	if err != nil {
		t.Fatal(err)
	}
	again, err := post(t, d, tn, credit(cust, "same-key", 1000))
	if err != nil || !again.Replayed || again.TransactionUUID != first.TransactionUUID || again.BalanceMg != 1000 {
		t.Fatalf("%+v %v", again, err)
	}
	for name, p := range map[string]ledger.Posting{
		"other quantity": credit(cust, "same-key", 2000),
		"other customer": credit(other, "same-key", 1000),
	} {
		if _, err := post(t, d, tn, p); !errors.Is(err, ledger.ErrKeyConflict) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := countEntries(t, d); n != 1 {
		t.Fatalf("%d entries", n)
	}
	// The same key in another tenant is a different posting.
	tb := d.SeedTenant(t, "B", "b.test", "active")
	cb := d.SeedCustomer(t, tb.ID, "9876500001")
	if p, err := post(t, d, tb, credit(cb, "same-key", 1000)); err != nil || p.Replayed {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestConcurrentDebitsNeverOverdraw(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	if _, err := post(t, d, tn, credit(cust, "credit-1", 10_000)); err != nil {
		t.Fatal(err)
	}
	const attempts = 40
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, refused := 0, 0
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := post(t, d, tn, debit(cust, "debit-"+string(rune('A'+i/26))+string(rune('a'+i%26)), 1000))
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, ledger.ErrInsufficientBalance):
				refused++
			default:
				t.Errorf("unexpected: %v", err)
			}
		}()
	}
	wg.Wait()
	if ok != 10 || refused != attempts-10 {
		t.Fatalf("%d succeeded, %d refused", ok, refused)
	}
	var bal int64
	if err := d.Admin.QueryRow(context.Background(), `SELECT COALESCE(SUM(quantity_mg),0) FROM ledger_entries`).Scan(&bal); err != nil || bal != 0 {
		t.Fatalf("balance %d %v", bal, err)
	}
}

func TestConcurrentSameKeyWritesOnce(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := post(t, d, tn, credit(cust, "one-key-for-all", 1000)); err != nil {
				t.Errorf("%v", err)
			}
		}()
	}
	wg.Wait()
	if n := countEntries(t, d); n != 1 {
		t.Fatalf("%d entries", n)
	}
}

func TestWalletsAreSeparatePerMetalAndTenant(t *testing.T) {
	d := testutil.NewDB(t)
	ta := d.SeedTenant(t, "A", "a.test", "active")
	tb := d.SeedTenant(t, "B", "b.test", "active")
	ca := d.SeedCustomer(t, ta.ID, "9876500001")
	cb := d.SeedCustomer(t, tb.ID, "9876500001")
	if _, err := post(t, d, ta, credit(ca, "k-gold-a1", 1000)); err != nil {
		t.Fatal(err)
	}
	// Silver wallet is empty even though the gold wallet is not.
	p := debit(ca, "k-silver-a", 1)
	p.Metal = "silver"
	if _, err := post(t, d, ta, p); !errors.Is(err, ledger.ErrInsufficientBalance) {
		t.Fatalf("silver: %v", err)
	}
	// Tenant B cannot touch tenant A's customer: the row is invisible, so no wallet can be made for it.
	if _, err := post(t, d, tb, credit(ca, "k-cross-b1", 1)); err == nil {
		t.Fatal("tenant B posted to tenant A's customer")
	}
	if _, err := post(t, d, tb, debit(cb, "k-debit-b1", 1)); !errors.Is(err, ledger.ErrInsufficientBalance) {
		t.Fatalf("B: %v", err)
	}
}

func TestKeyReusedForADifferentPostingIsAConflict(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	base := credit(cust, "one-key-1", 1000)
	if _, err := post(t, d, tn, base); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(p *ledger.Posting){
		"other metal":    func(p *ledger.Posting) { p.Metal = "silver" },
		"other paid":     func(p *ledger.Posting) { p.PaidPaise++ },
		"other rate":     func(p *ledger.Posting) { p.RatePaiseG++ },
		"other discount": func(p *ledger.Posting) { p.DiscountPaise = 5 },
		"other quantity": func(p *ledger.Posting) { p.QuantityMg++ },
		"other value":    func(p *ledger.Posting) { p.ValuePaise++ },
		"other mode":     func(p *ledger.Posting) { p.PaymentMode = "" },
		"other quote":    func(p *ledger.Posting) { p.QuoteID = 7 },
	} {
		p := base
		mutate(&p)
		if _, err := post(t, d, tn, p); !errors.Is(err, ledger.ErrKeyConflict) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The identical posting still replays.
	if p, err := post(t, d, tn, base); err != nil || !p.Replayed {
		t.Fatalf("%+v %v", p, err)
	}
	if n := countEntries(t, d); n != 1 {
		t.Fatalf("%d entries", n)
	}
}

func TestBalanceForReadsWithoutAWallet(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	read := func() int64 {
		var n int64
		err := d.App.WithTenantTx(db.WithTenantID(context.Background(), tn.ID), func(ctx context.Context, tx pgx.Tx) error {
			var err error
			n, err = ledger.BalanceFor(ctx, tx, cust, "gold")
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if read() != 0 {
		t.Fatal("empty balance not zero")
	}
	var wallets int
	_ = d.Admin.QueryRow(context.Background(), `SELECT count(*) FROM wallets`).Scan(&wallets)
	if wallets != 0 {
		t.Fatal("reading a balance created a wallet")
	}
	if _, err := post(t, d, tn, credit(cust, "k-credit-1", 750)); err != nil {
		t.Fatal(err)
	}
	if read() != 750 {
		t.Fatal("balance wrong")
	}
}

func countWallets(t *testing.T, d *testutil.DB) int {
	t.Helper()
	var n int
	if err := d.Admin.QueryRow(context.Background(), `SELECT count(*) FROM wallets`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestKeyConflictCreatesNoWallet(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	one := d.SeedCustomer(t, tn.ID, "9876500001")
	two := d.SeedCustomer(t, tn.ID, "9876500002")
	if _, err := post(t, d, tn, credit(one, "wallet-key-1", 1000)); err != nil {
		t.Fatal(err)
	}
	if countWallets(t, d) != 1 {
		t.Fatalf("%d wallets after the first posting", countWallets(t, d))
	}
	// The same key for another customer, and for the other metal of the same customer, is refused without
	// leaving an empty wallet behind.
	// The caller commits even though the posting failed, so anything the posting wrote would stay.
	postAndCommit := func(p ledger.Posting) error {
		var perr error
		err := d.App.WithTenantTx(db.WithTenantID(context.Background(), tn.ID), func(ctx context.Context, tx pgx.Tx) error {
			_, perr = ledger.Post(ctx, tx, p)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return perr
	}
	other := credit(two, "wallet-key-1", 1000)
	if err := postAndCommit(other); !errors.Is(err, ledger.ErrKeyConflict) {
		t.Fatalf("other customer: %v", err)
	}
	silver := credit(one, "wallet-key-1", 1000)
	silver.Metal = "silver"
	if err := postAndCommit(silver); !errors.Is(err, ledger.ErrKeyConflict) {
		t.Fatalf("other metal: %v", err)
	}
	if n := countWallets(t, d); n != 1 {
		t.Fatalf("%d wallets, a conflicting retry created one", n)
	}
}
