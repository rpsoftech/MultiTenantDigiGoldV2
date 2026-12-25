package ledger_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

func reverse(d *testutil.DB, tn testutil.Tenant, entry string) (ledger.Reversal, error) {
	var out ledger.Reversal
	err := d.App.WithTenantTx(db.WithTenantID(context.Background(), tn.ID), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = ledger.Reverse(ctx, tx, entry, time.Now().UTC())
		return err
	})
	return out, err
}

func TestReverseWritesMirrorEntryOnce(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	c, err := post(t, d, tn, credit(cust, "credit-1", 5000))
	if err != nil {
		t.Fatal(err)
	}
	r, err := reverse(d, tn, c.EntryUUID)
	if err != nil || r.BalanceMg != 0 || r.EntryUUID == "" {
		t.Fatalf("%+v %v", r, err)
	}
	var qty, amount int64
	var same bool
	if err := d.Admin.QueryRow(context.Background(), `
		SELECT r.quantity_mg, r.amount_paise, r.transaction_id = o.transaction_id
		FROM ledger_entries r JOIN ledger_entries o ON o.id = r.reverses_entry_id
		WHERE r.uuid = $1::uuid AND o.uuid = $2::uuid`, r.EntryUUID, c.EntryUUID).Scan(&qty, &amount, &same); err != nil {
		t.Fatal(err)
	}
	if qty != -5000 || amount != -5000*600 || !same {
		t.Fatalf("mirror %d %d %v", qty, amount, same)
	}
	// Second reversal is refused and writes nothing.
	if _, err := reverse(d, tn, c.EntryUUID); !errors.Is(err, ledger.ErrAlreadyReversed) {
		t.Fatalf("second reversal: %v", err)
	}
	if n := countEntries(t, d); n != 2 {
		t.Fatalf("%d entries", n)
	}
}

func TestReverseRefusals(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	other := d.SeedTenant(t, "B", "b.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	c, _ := post(t, d, tn, credit(cust, "credit-1", 5000))
	w, err := post(t, d, tn, debit(cust, "debit-01", 3000))
	if err != nil {
		t.Fatal(err)
	}
	// The credit was partly withdrawn: reversing it would overdraw.
	if _, err := reverse(d, tn, c.EntryUUID); !errors.Is(err, ledger.ErrInsufficientBalance) {
		t.Fatalf("overdraw: %v", err)
	}
	// Another tenant cannot see the entry.
	if _, err := reverse(d, other, c.EntryUUID); !errors.Is(err, ledger.ErrEntryNotFound) {
		t.Fatalf("other tenant: %v", err)
	}
	for _, bad := range []string{"00000000-0000-0000-0000-000000000000", "not-a-uuid"} {
		if _, err := reverse(d, tn, bad); !errors.Is(err, ledger.ErrEntryNotFound) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	// A withdrawal can be reversed; the reversing entry itself cannot.
	r, err := reverse(d, tn, w.EntryUUID)
	if err != nil || r.BalanceMg != 5000 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := reverse(d, tn, r.EntryUUID); !errors.Is(err, ledger.ErrNotReversible) {
		t.Fatalf("reverse a reversal: %v", err)
	}
}

func TestConcurrentReversalsOneWins(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	c, err := post(t, d, tn, credit(cust, "credit-1", 5000))
	if err != nil {
		t.Fatal(err)
	}
	const n = 12
	var wg sync.WaitGroup
	var mu sync.Mutex
	var won, already int
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := reverse(d, tn, c.EntryUUID)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				won++
			case errors.Is(err, ledger.ErrAlreadyReversed):
				already++
			default:
				t.Errorf("unexpected: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if won != 1 || already != n-1 {
		t.Fatalf("won %d already %d", won, already)
	}
	var bal int64
	if err := d.Admin.QueryRow(context.Background(), `SELECT balance_mg FROM wallet_balances`).Scan(&bal); err != nil || bal != 0 {
		t.Fatalf("balance %d %v", bal, err)
	}
}

// The unique index holds on its own, without the ledger code: raw inserts of two reversals of one entry.
func TestUniqueIndexRejectsSecondReversalWithoutLedgerCode(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	c, _ := post(t, d, tn, credit(cust, "credit-1", 5000))
	ins := `INSERT INTO ledger_entries (tenant_id, wallet_id, transaction_id, metal, quantity_mg, amount_paise, reverses_entry_id)
		SELECT tenant_id, wallet_id, transaction_id, metal, -quantity_mg, -amount_paise, id FROM ledger_entries WHERE uuid = $1::uuid`
	if _, err := d.Admin.Exec(context.Background(), ins, c.EntryUUID); err != nil {
		t.Fatal(err)
	}
	_, err := d.Admin.Exec(context.Background(), ins, c.EntryUUID)
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "23505" || pe.ConstraintName != "ledger_entries_reverses_once" {
		t.Fatalf("second raw reversal: %v", err)
	}
	// Plain entries (reverses_entry_id NULL) are not limited by the partial index.
	if _, err := post(t, d, tn, credit(cust, "credit-2", 100)); err != nil {
		t.Fatal(err)
	}
	if _, err := post(t, d, tn, credit(cust, "credit-3", 100)); err != nil {
		t.Fatal(err)
	}
}

// A retry of the original posting after it was reversed must still replay, not report a key conflict.
func TestPostReplayStillWorksAfterReversal(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	first, err := post(t, d, tn, credit(cust, "credit-1", 5000))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reverse(d, tn, first.EntryUUID); err != nil {
		t.Fatal(err)
	}
	again, err := post(t, d, tn, credit(cust, "credit-1", 5000))
	if err != nil || !again.Replayed || again.TransactionUUID != first.TransactionUUID || again.BalanceMg != 0 {
		t.Fatalf("%+v %v", again, err)
	}
	if n := countEntries(t, d); n != 2 {
		t.Fatalf("%d entries", n)
	}
}

func TestReverseNeedsATenantAndATime(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	c, _ := post(t, d, tn, credit(cust, "credit-1", 5000))
	err := d.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := ledger.Reverse(ctx, tx, c.EntryUUID, time.Now())
		return err
	})
	if !errors.Is(err, db.ErrNoTenant) {
		t.Fatalf("no tenant: %v", err)
	}
	err = d.App.WithTenantTx(db.WithTenantID(context.Background(), tn.ID), func(ctx context.Context, tx pgx.Tx) error {
		_, err := ledger.Reverse(ctx, tx, c.EntryUUID, time.Time{})
		return err
	})
	if !errors.Is(err, ledger.ErrBadPosting) {
		t.Fatalf("zero time: %v", err)
	}
	if n := countEntries(t, d); n != 1 {
		t.Fatalf("%d entries", n)
	}
}
