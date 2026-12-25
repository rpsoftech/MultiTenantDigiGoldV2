package ledger_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// This file holds the money invariants of the ledger: replay of every posting type, random sequences checked
// against a model, concurrent writers on one wallet and reversal at most once. Set LEDGER_SEED to replay a run.

// baseSeed is LEDGER_SEED when set, else the clock.
func baseSeed(t *testing.T) int64 {
	t.Helper()
	if s := os.Getenv("LEDGER_SEED"); s != "" {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			t.Fatalf("LEDGER_SEED: %v", err)
		}
		return v
	}
	return time.Now().UnixNano()
}

// printSeedOnFailure tells how to replay a failed random run. A run is seed, seed+1, ... so the base seed is enough.
func printSeedOnFailure(t *testing.T, base int64) {
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("failed: rerun with LEDGER_SEED=%d", base)
		}
	})
}

// postable builds a valid posting of every type the ledger accepts. A new value of txn_type_t must be added here
// (or to unpostable), or TestEveryTransactionTypeIsClassified fails.
var postable = map[string]func(customer int64, key string, mg int64) ledger.Posting{
	ledger.TypeBuyCounter: credit,
	ledger.TypeSIPBuy:     sipBuy,
	ledger.TypeBuyOnline:  onlineBuy,
	ledger.TypeWithdrawal: debit,
}

// unpostable are enum values no ledger writer may use yet. Post refuses them.
var unpostable = []string{"adjustment"}

func TestEveryTransactionTypeIsClassified(t *testing.T) {
	d := testutil.NewDB(t)
	rows, err := d.Admin.Query(context.Background(), `SELECT unnest(enum_range(NULL::txn_type_t))::text`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		seen[v] = true
		_, isPost := postable[v]
		isNo := false
		for _, u := range unpostable {
			isNo = isNo || u == v
		}
		if isPost == isNo {
			t.Errorf("transaction type %q is not classified: add it to postable, with replay coverage, or to unpostable", v)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for v := range postable {
		if !seen[v] {
			t.Errorf("postable type %q is not in txn_type_t", v)
		}
	}
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	for _, typ := range unpostable {
		p := credit(cust, "unpostable-"+typ, 100)
		p.Type = typ
		if _, err := post(t, d, tn, p); !errors.Is(err, ledger.ErrBadPosting) {
			t.Errorf("type %q: %v", typ, err)
		}
	}
	if n := countEntries(t, d); n != 0 {
		t.Fatalf("%d entries from refused types", n)
	}
}

// Replaying every kind of posting with its key returns the first result and writes nothing more, in the same
// transaction and in a new one, and a changed amount under the key is a conflict.
func TestReplayOfEveryPostingType(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	if _, err := post(t, d, tn, credit(cust, "seed-credit", 100_000)); err != nil {
		t.Fatal(err)
	}
	for typ, build := range postable {
		t.Run(typ, func(t *testing.T) {
			key := "replay-" + typ
			before := countEntries(t, d)
			first, err := post(t, d, tn, build(cust, key, 700))
			if err != nil || first.Replayed || first.EntryUUID == "" {
				t.Fatalf("first: %+v %v", first, err)
			}
			for i := 0; i < 3; i++ {
				again, err := post(t, d, tn, build(cust, key, 700))
				if err != nil || !again.Replayed || again.TransactionUUID != first.TransactionUUID ||
					again.TransactionID != first.TransactionID || again.BalanceMg != first.BalanceMg {
					t.Fatalf("replay %d: %+v want %+v (%v)", i, again, first, err)
				}
			}
			// Twice in one database transaction.
			err = d.App.WithTenantTx(db.WithTenantID(context.Background(), tn.ID), func(ctx context.Context, tx pgx.Tx) error {
				a, err := ledger.Post(ctx, tx, build(cust, key, 700))
				if err != nil || !a.Replayed {
					return fmt.Errorf("first in tx: %+v %v", a, err)
				}
				b, err := ledger.Post(ctx, tx, build(cust, key, 700))
				if err != nil || !b.Replayed || b.TransactionUUID != a.TransactionUUID {
					return fmt.Errorf("second in tx: %+v %v", b, err)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := countEntries(t, d) - before; got != 1 {
				t.Fatalf("%d entries written, want 1", got)
			}
			if _, err := post(t, d, tn, build(cust, key, 701)); !errors.Is(err, ledger.ErrKeyConflict) {
				t.Fatalf("changed amount: %v", err)
			}
			if got := countEntries(t, d) - before; got != 1 {
				t.Fatalf("a conflicting retry wrote: %d entries", got)
			}
		})
	}
}

// A failed debit leaves nothing behind, so the same key can be used again once the balance allows it.
func TestRefusedDebitDoesNotBurnItsKey(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	if _, err := post(t, d, tn, debit(cust, "late-debit", 500)); !errors.Is(err, ledger.ErrInsufficientBalance) {
		t.Fatalf("empty wallet: %v", err)
	}
	if _, err := post(t, d, tn, credit(cust, "fund", 500)); err != nil {
		t.Fatal(err)
	}
	p, err := post(t, d, tn, debit(cust, "late-debit", 500))
	if err != nil || p.Replayed || p.BalanceMg != 0 {
		t.Fatalf("%+v %v", p, err)
	}
}

type op struct {
	kind  string // "post" or "reverse"
	key   string
	entry string
	typ   string
	mg    int64 // signed
	cust  int64
	metal string
}

// model is what the ledger must say, kept by the test from the answers it got.
type model struct {
	balance  map[string]int64 // customer/metal -> mg
	paise    map[string]int64
	entries  []modelEntry
	reversed map[string]bool
	posted   map[string]ledger.Posted
	ops      map[string]op
}

type modelEntry struct {
	uuid     string
	wallet   string
	mg       int64
	paise    int64
	reversal bool
}

func walletKey(c int64, m string) string { return fmt.Sprintf("%d/%s", c, m) }

func newModel() *model {
	return &model{balance: map[string]int64{}, paise: map[string]int64{}, reversed: map[string]bool{},
		posted: map[string]ledger.Posted{}, ops: map[string]op{}}
}

// TestRandomSequencesKeepBalanceEqualToLedger runs seeded random sequences of buy, SIP buy, withdraw, replay and
// reverse over several customers and both metals. After every step the answer must match the model, the balance
// read through the ledger must equal the model, and at the end the stored entries must add up wallet by wallet.
func TestRandomSequencesKeepBalanceEqualToLedger(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	steps, runs := 150, 6
	if testing.Short() {
		steps, runs = 40, 2
	}
	base := baseSeed(t)
	printSeedOnFailure(t, base)
	for r := 0; r < runs; r++ {
		seed := base + int64(r)
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			customers := make([]int64, 3)
			for i := range customers {
				customers[i] = d.SeedCustomer(t, tn.ID, fmt.Sprintf("98765%02d%03d", r, i))
			}
			m := newModel()
			var keys []string
			for step := 0; step < steps; step++ {
				cust := customers[rng.Intn(len(customers))]
				metal := []string{"gold", "silver"}[rng.Intn(2)]
				w := walletKey(cust, metal)
				switch pick := rng.Intn(10); {
				case pick < 4: // buy
					typ := []string{ledger.TypeBuyCounter, ledger.TypeSIPBuy}[rng.Intn(2)]
					mg := int64(1 + rng.Intn(5000))
					key := fmt.Sprintf("s%d-r%d-%d", seed, r, step)
					p := postable[typ](cust, key, mg)
					p.Metal = metal
					got, err := post(t, d, tn, p)
					if err != nil {
						t.Fatalf("step %d buy: %v", step, err)
					}
					m.balance[w] += mg
					m.paise[w] += p.ValuePaise
					m.entries = append(m.entries, modelEntry{got.EntryUUID, w, mg, p.ValuePaise, false})
					m.posted[key] = got
					m.ops[key] = op{kind: "post", key: key, typ: typ, mg: mg, cust: cust, metal: metal}
					keys = append(keys, key)
				case pick < 6: // withdraw, sometimes more than the balance
					mg := int64(1 + rng.Intn(4000))
					key := fmt.Sprintf("s%d-r%d-%d", seed, r, step)
					p := debit(cust, key, mg)
					p.Metal = metal
					got, err := post(t, d, tn, p)
					if m.balance[w] < mg {
						if !errors.Is(err, ledger.ErrInsufficientBalance) {
							t.Fatalf("step %d: overdraw of %d on balance %d gave %v", step, mg, m.balance[w], err)
						}
						break
					}
					if err != nil {
						t.Fatalf("step %d withdraw: %v", step, err)
					}
					m.balance[w] -= mg
					m.paise[w] -= p.ValuePaise
					m.entries = append(m.entries, modelEntry{got.EntryUUID, w, -mg, -p.ValuePaise, false})
					m.posted[key] = got
					m.ops[key] = op{kind: "post", key: key, typ: ledger.TypeWithdrawal, mg: -mg, cust: cust, metal: metal}
					keys = append(keys, key)
				case pick < 8: // replay an earlier posting
					if len(keys) == 0 {
						break
					}
					o := m.ops[keys[rng.Intn(len(keys))]]
					p := postable[o.typ](o.cust, o.key, absInt(o.mg))
					p.Metal = o.metal
					got, err := post(t, d, tn, p)
					first := m.posted[o.key]
					if err != nil || !got.Replayed || got.TransactionUUID != first.TransactionUUID {
						t.Fatalf("step %d replay of %s: %+v %v", step, o.key, got, err)
					}
					if want := m.balance[walletKey(o.cust, o.metal)]; got.BalanceMg != want {
						t.Fatalf("step %d replay balance %d, model %d", step, got.BalanceMg, want)
					}
				default: // reverse any entry, reversals included
					if len(m.entries) == 0 {
						break
					}
					i := rng.Intn(len(m.entries))
					e := m.entries[i]
					got, err := reverse(d, tn, e.uuid)
					switch {
					case e.reversal:
						if !errors.Is(err, ledger.ErrNotReversible) {
							t.Fatalf("step %d: reversing a reversal gave %v", step, err)
						}
					case m.reversed[e.uuid]:
						if !errors.Is(err, ledger.ErrAlreadyReversed) {
							t.Fatalf("step %d: second reversal gave %v", step, err)
						}
					case m.balance[e.wallet]-e.mg < 0:
						if !errors.Is(err, ledger.ErrInsufficientBalance) {
							t.Fatalf("step %d: reversal below zero gave %v", step, err)
						}
					default:
						if err != nil {
							t.Fatalf("step %d reverse: %v", step, err)
						}
						m.reversed[e.uuid] = true
						m.balance[e.wallet] -= e.mg
						m.paise[e.wallet] -= e.paise
						m.entries = append(m.entries, modelEntry{got.EntryUUID, e.wallet, -e.mg, -e.paise, true})
						if got.BalanceMg != m.balance[e.wallet] {
							t.Fatalf("step %d: reversal balance %d, model %d", step, got.BalanceMg, m.balance[e.wallet])
						}
					}
				}
				for _, c := range customers {
					for _, mt := range []string{"gold", "silver"} {
						if got := ledgerBalance(t, d, tn, c, mt); got != m.balance[walletKey(c, mt)] {
							t.Fatalf("step %d: %s balance %d, model %d", step, walletKey(c, mt), got, m.balance[walletKey(c, mt)])
						}
					}
				}
			}
			checkStoredLedger(t, d, tn, customers, m)
		})
	}
}

func absInt(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

func ledgerBalance(t *testing.T, d *testutil.DB, tn testutil.Tenant, cust int64, metal string) int64 {
	t.Helper()
	var n int64
	err := d.App.WithTenantTx(db.WithTenantID(context.Background(), tn.ID), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		n, err = ledger.BalanceFor(ctx, tx, cust, metal)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// checkStoredLedger reads the rows as the owner and checks what must hold whatever order the steps came in.
func checkStoredLedger(t *testing.T, d *testutil.DB, tn testutil.Tenant, customers []int64, m *model) {
	t.Helper()
	ctx := context.Background()
	for _, c := range customers {
		for _, mt := range []string{"gold", "silver"} {
			var qty, paise int64
			if err := d.Admin.QueryRow(ctx, `
				SELECT COALESCE(SUM(l.quantity_mg),0), COALESCE(SUM(l.amount_paise),0)
				FROM ledger_entries l JOIN wallets w ON w.id = l.wallet_id
				WHERE w.customer_id = $1 AND w.metal = $2::metal_t`, c, mt).Scan(&qty, &paise); err != nil {
				t.Fatal(err)
			}
			w := walletKey(c, mt)
			if qty != m.balance[w] || paise != m.paise[w] {
				t.Fatalf("%s: stored %d mg %d paise, model %d mg %d paise", w, qty, paise, m.balance[w], m.paise[w])
			}
			if qty < 0 {
				t.Fatalf("%s went negative: %d", w, qty)
			}
		}
	}
	var dup int
	if err := d.Admin.QueryRow(ctx, `SELECT count(*) FROM (SELECT reverses_entry_id FROM ledger_entries
		WHERE reverses_entry_id IS NOT NULL GROUP BY 1 HAVING count(*) > 1) x`).Scan(&dup); err != nil || dup != 0 {
		t.Fatalf("entries reversed twice: %d %v", dup, err)
	}
	// A reversing entry mirrors its original exactly and stays in the original's transaction and wallet.
	var bad int
	if err := d.Admin.QueryRow(ctx, `SELECT count(*) FROM ledger_entries r JOIN ledger_entries o ON o.id = r.reverses_entry_id
		WHERE r.quantity_mg <> -o.quantity_mg OR r.amount_paise <> -o.amount_paise OR r.transaction_id <> o.transaction_id
		   OR r.wallet_id <> o.wallet_id OR r.metal <> o.metal`).Scan(&bad); err != nil || bad != 0 {
		t.Fatalf("reversals that do not mirror: %d %v", bad, err)
	}
	// One entry per posting, and signs follow the type.
	if err := d.Admin.QueryRow(ctx, `SELECT count(*) FROM transactions t WHERE t.tenant_id = $1 AND
		(SELECT count(*) FROM ledger_entries e WHERE e.transaction_id = t.id AND e.reverses_entry_id IS NULL) <> 1`, tn.ID).Scan(&bad); err != nil || bad != 0 {
		t.Fatalf("transactions without exactly one original entry: %d %v", bad, err)
	}
	if err := d.Admin.QueryRow(ctx, `SELECT count(*) FROM transactions t JOIN ledger_entries e ON e.transaction_id = t.id
		WHERE e.reverses_entry_id IS NULL AND ((t.type = 'withdrawal') <> (e.quantity_mg < 0) OR (e.quantity_mg < 0) <> (e.amount_paise < 0))`).Scan(&bad); err != nil || bad != 0 {
		t.Fatalf("entries whose sign disagrees with the type: %d %v", bad, err)
	}
	want := len(m.entries)
	var got int
	if err := d.Admin.QueryRow(ctx, `SELECT count(*) FROM ledger_entries l JOIN wallets w ON w.id = l.wallet_id
		WHERE w.customer_id = ANY($1)`, customers).Scan(&got); err != nil || got != want {
		t.Fatalf("%d stored entries, model %d (%v)", got, want, err)
	}
}

// Writers on one wallet, with credits, debits, replays and reversals mixed, must finish (no deadlock), never take
// the balance below zero and leave exactly what the answers they got add up to.
func TestConcurrentMixedWritersOnOneWallet(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	rounds := 5
	if testing.Short() {
		rounds = 2
	}
	for round := 0; round < rounds; round++ {
		cust := d.SeedCustomer(t, tn.ID, fmt.Sprintf("98765001%02d", round))
		pre := make([]ledger.Posted, 4)
		for i := range pre {
			p, err := post(t, d, tn, credit(cust, fmt.Sprintf("pre-%d-%d", round, i), 5000))
			if err != nil {
				t.Fatal(err)
			}
			pre[i] = p
		}
		ctx, cancel := context.WithTimeout(db.WithTenantID(context.Background(), tn.ID), 60*time.Second)
		var (
			mu       sync.Mutex
			net      int64 = 20_000
			wg       sync.WaitGroup
			reversed = map[string]int{}
			start    = make(chan struct{})
		)
		run := func(f func() (int64, error, string)) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				delta, err, rev := f()
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					net += delta
					if rev != "" {
						reversed[rev]++
					}
				case errors.Is(err, ledger.ErrInsufficientBalance), errors.Is(err, ledger.ErrAlreadyReversed):
				default:
					t.Errorf("unexpected: %v", err)
				}
			}()
		}
		doPost := func(p ledger.Posting) (int64, error, string) {
			var got ledger.Posted
			err := d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
				var err error
				got, err = ledger.Post(ctx, tx, p)
				return err
			})
			if err != nil || got.Replayed {
				return 0, err, ""
			}
			return p.QuantityMg, nil, ""
		}
		for i := 0; i < 25; i++ {
			p := debit(cust, fmt.Sprintf("d-%d-%d", round, i), 1500)
			run(func() (int64, error, string) { return doPost(p) })
		}
		for i := 0; i < 8; i++ {
			p := credit(cust, fmt.Sprintf("c-%d-%d", round, i), 700)
			run(func() (int64, error, string) { return doPost(p) })
			// Every credit is also sent twice with the same key: only one may count.
			run(func() (int64, error, string) { return doPost(p) })
		}
		for _, e := range pre {
			e := e
			for j := 0; j < 3; j++ {
				run(func() (int64, error, string) {
					err := d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
						_, err := ledger.Reverse(ctx, tx, e.EntryUUID, time.Now().UTC())
						return err
					})
					if err != nil {
						return 0, err, ""
					}
					return -5000, nil, e.EntryUUID
				})
			}
		}
		close(start)
		wg.Wait()
		stalled := ctx.Err() != nil
		cancel()
		if stalled {
			t.Fatal("writers did not finish in time: deadlock or stall")
		}
		for u, n := range reversed {
			if n > 1 {
				t.Errorf("entry %s reversed %d times", u, n)
			}
		}
		if got := ledgerBalance(t, d, tn, cust, "gold"); got != net || got < 0 {
			t.Fatalf("round %d: balance %d, answers add up to %d", round, got, net)
		}
		var credits int
		if err := d.Admin.QueryRow(context.Background(), `SELECT count(*) FROM transactions WHERE customer_id = $1 AND idempotency_key LIKE 'c-%'`, cust).Scan(&credits); err != nil || credits > 8 {
			t.Fatalf("round %d: %d credit transactions for 8 keys (%v)", round, credits, err)
		}
	}
}

// Writers on many wallets at once, with debits that fail, must not deadlock each other.
func TestConcurrentWritersOnManyWalletsDoNotDeadlock(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	const customers = 6
	ids := make([]int64, customers)
	for i := range ids {
		ids[i] = d.SeedCustomer(t, tn.ID, fmt.Sprintf("987650020%d", i))
	}
	var wg sync.WaitGroup
	var errs sync.Map
	for i := 0; i < 120; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := ids[i%customers]
			var p ledger.Posting
			if i%3 == 0 {
				p = debit(c, fmt.Sprintf("many-%d", i), 300)
			} else {
				p = credit(c, fmt.Sprintf("many-%d", i), 500)
			}
			if i%2 == 0 {
				p.Metal = "silver"
			}
			if _, err := post(t, d, tn, p); err != nil && !errors.Is(err, ledger.ErrInsufficientBalance) {
				errs.Store(i, err)
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("writers did not finish: deadlock or stall")
	}
	errs.Range(func(k, v any) bool { t.Errorf("writer %v: %v", k, v); return true })
	var neg int
	if err := d.Admin.QueryRow(context.Background(), `SELECT count(*) FROM (SELECT wallet_id FROM ledger_entries GROUP BY 1 HAVING SUM(quantity_mg) < 0) x`).Scan(&neg); err != nil || neg != 0 {
		t.Fatalf("%d wallets negative (%v)", neg, err)
	}
}

// An entry is reversed once whoever asks, however they ask: one at a time, many at once, and by hand through SQL.
func TestReversalOncePerEntry(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	for typ, build := range postable {
		t.Run(typ, func(t *testing.T) {
			if typ == ledger.TypeWithdrawal {
				if _, err := post(t, d, tn, credit(cust, "w-fund", 10_000)); err != nil {
					t.Fatal(err)
				}
			}
			p, err := post(t, d, tn, build(cust, "once-"+typ, 1000))
			if err != nil {
				t.Fatal(err)
			}
			if typ == ledger.TypeWithdrawal {
				// Give the wallet room so the reversal of a debit is never refused for balance.
				if _, err := post(t, d, tn, credit(cust, "w-room", 10_000)); err != nil {
					t.Fatal(err)
				}
			}
			var wg sync.WaitGroup
			var mu sync.Mutex
			won, lost := 0, 0
			for i := 0; i < 10; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, err := reverse(d, tn, p.EntryUUID)
					mu.Lock()
					defer mu.Unlock()
					switch {
					case err == nil:
						won++
					case errors.Is(err, ledger.ErrAlreadyReversed):
						lost++
					default:
						t.Errorf("unexpected: %v", err)
					}
				}()
			}
			wg.Wait()
			if won != 1 || lost != 9 {
				t.Fatalf("%d reversals won, %d refused", won, lost)
			}
			if _, err := reverse(d, tn, p.EntryUUID); !errors.Is(err, ledger.ErrAlreadyReversed) {
				t.Fatalf("later reversal: %v", err)
			}
			var n int
			if err := d.Admin.QueryRow(context.Background(), `SELECT count(*) FROM ledger_entries r JOIN ledger_entries o ON o.id = r.reverses_entry_id
				WHERE o.uuid = $1::uuid`, p.EntryUUID).Scan(&n); err != nil || n != 1 {
				t.Fatalf("%d reversing entries (%v)", n, err)
			}
			// The reversal itself cannot be reversed to bring the entry back.
			var revUUID string
			if err := d.Admin.QueryRow(context.Background(), `SELECT r.uuid::text FROM ledger_entries r JOIN ledger_entries o ON o.id = r.reverses_entry_id
				WHERE o.uuid = $1::uuid`, p.EntryUUID).Scan(&revUUID); err != nil {
				t.Fatal(err)
			}
			if _, err := reverse(d, tn, revUUID); !errors.Is(err, ledger.ErrNotReversible) {
				t.Fatalf("reversing the reversal: %v", err)
			}
		})
	}
}

// Another tenant's entries, wallets and keys do not exist for this tenant.
func TestLedgerAcrossTenants(t *testing.T) {
	d := testutil.NewDB(t)
	a := d.SeedTenant(t, "A", "a.test", "active")
	b := d.SeedTenant(t, "B", "b.test", "active")
	ca := d.SeedCustomer(t, a.ID, "9876500001")
	cb := d.SeedCustomer(t, b.ID, "9876500001")
	pa, err := post(t, d, a, credit(ca, "shared-key", 1000))
	if err != nil {
		t.Fatal(err)
	}
	// The other tenant cannot see the entry to reverse it, and nothing is written.
	if _, err := reverse(d, b, pa.EntryUUID); !errors.Is(err, ledger.ErrEntryNotFound) {
		t.Fatalf("cross tenant reversal: %v", err)
	}
	// Tenant A's customer id means nothing inside tenant B: no wallet is created, nothing is posted.
	if _, err := post(t, d, b, credit(ca, "other-key", 1000)); err == nil {
		t.Fatal("posted to another tenant's customer")
	}
	// The same key is a different posting in each tenant.
	pb, err := post(t, d, b, credit(cb, "shared-key", 1000))
	if err != nil || pb.Replayed || pb.TransactionUUID == pa.TransactionUUID {
		t.Fatalf("%+v %v", pb, err)
	}
	if got := ledgerBalance(t, d, a, ca, "gold"); got != 1000 {
		t.Fatalf("A balance %d", got)
	}
	if got := ledgerBalance(t, d, b, ca, "gold"); got != 0 {
		t.Fatalf("A's customer seen from B has %d", got)
	}
	var n int
	if err := d.Admin.QueryRow(context.Background(), `SELECT count(*) FROM ledger_entries WHERE reverses_entry_id IS NOT NULL`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d reversals written across tenants (%v)", n, err)
	}
	if n := countEntries(t, d); n != 2 {
		t.Fatalf("%d entries", n)
	}
}
