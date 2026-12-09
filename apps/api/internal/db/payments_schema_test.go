package db_test

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// Rows written under the old razorpay_* columns survive migration 0006 as provider 'razorpay'.
func TestPaymentsBackfillKeepsExistingRowsAsRazorpay(t *testing.T) {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("REQUIRE_TEST_DB") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	name := "t_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	}()
	u, _ := url.Parse(base)
	u.Path = "/" + name
	p, err := db.Connect(ctx, u.String(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	all, err := readAll(osDirFS(t))
	if err != nil {
		t.Fatal(err)
	}
	before, full := fstest.MapFS{}, fstest.MapFS{}
	for n, b := range all {
		full[n] = &fstest.MapFile{Data: b}
		if n < "0006" {
			before[n] = &fstest.MapFile{Data: b}
		}
	}
	if _, ok := all["0006_schema_gaps.sql"]; !ok {
		t.Fatal("0006_schema_gaps.sql missing")
	}
	if _, err := db.Migrate(ctx, p, before); err != nil {
		t.Fatal(err)
	}
	// Foreign keys are not the subject here: skip them for the seed rows.
	if _, err := p.Raw().Exec(ctx, `
		SET session_replication_role = replica;
		INSERT INTO payments (tenant_id, transaction_id, razorpay_order_id, razorpay_payment_id, status, amount_paise)
		VALUES (1, 1, 'order_1', 'pay_1', 'captured', 5000), (1, 2, NULL, NULL, 'created', 700);
		SET session_replication_role = DEFAULT;`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate(ctx, p, full); err != nil {
		t.Fatal(err)
	}
	rows, err := p.Raw().Query(ctx, `SELECT provider, provider_order_id, provider_payment_id, amount_paise FROM payments ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row struct {
		provider       string
		order, payment *string
		amount         int64
	}
	var got []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.provider, &r.order, &r.payment, &r.amount); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if len(got) != 2 || got[0].provider != "razorpay" || got[0].order == nil || *got[0].order != "order_1" ||
		got[0].payment == nil || *got[0].payment != "pay_1" || got[1].payment != nil || got[0].amount != 5000 || got[1].provider != "razorpay" || got[1].order != nil {
		t.Fatalf("%+v", got)
	}
}

func TestPaymentsReferencesAreUniquePerProvider(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	seed := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, seed.ID, "9876500001")
	var wallet, txn int64
	if err := d.Admin.QueryRow(ctx, `INSERT INTO wallets (tenant_id, customer_id, metal) VALUES ($1, $2, 'gold') RETURNING id`,
		seed.ID, cust).Scan(&wallet); err != nil {
		t.Fatal(err)
	}
	if err := d.Admin.QueryRow(ctx, `INSERT INTO transactions (tenant_id, customer_id, wallet_id, type, amount_paise, quantity_mg, rate_paise_g, ip, idempotency_key)
		VALUES ($1, $2, $3, 'buy_online', 100, 1, 100, '10.0.0.1', 'k1') RETURNING id`, seed.ID, cust, wallet).Scan(&txn); err != nil {
		t.Fatal(err)
	}
	ins := func(provider, order, payment string) error {
		_, err := d.Admin.Exec(ctx, `INSERT INTO payments (tenant_id, transaction_id, provider, provider_order_id, provider_payment_id, status, amount_paise)
			VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), NULLIF($5, ''), 'created', 100)`, seed.ID, txn, provider, order, payment)
		return err
	}
	if err := ins("razorpay", "o1", "p1"); err != nil {
		t.Fatal(err)
	}
	if err := ins("otherpay", "o1", "p1"); err != nil {
		t.Fatalf("same references under another provider must be allowed: %v", err)
	}
	code := func(err error) (string, string) {
		var pe *pgconn.PgError
		if errors.As(err, &pe) {
			return pe.Code, pe.ConstraintName
		}
		return "", ""
	}
	if c, n := code(ins("razorpay", "o1", "p2")); c != "23505" || n != "payments_provider_order_key" {
		t.Errorf("duplicate order within a provider: %s %s", c, n)
	}
	if c, n := code(ins("razorpay", "o2", "p1")); c != "23505" || n != "payments_provider_payment_key" {
		t.Errorf("duplicate payment within a provider: %s %s", c, n)
	}
	if c, _ := code(ins("", "o9", "p9")); c != "23502" {
		t.Errorf("payment without a provider: %s", c)
	}
	for _, blank := range []string{"", "  ", "	", "Razorpay", "bad name"} {
		_, err := d.Admin.Exec(ctx, `INSERT INTO payments (tenant_id, transaction_id, provider, status, amount_paise) VALUES ($1, $2, $3, 'created', 1)`,
			seed.ID, txn, blank)
		if c, n := code(err); c != "23514" || n != "payments_provider_format" {
			t.Errorf("blank provider %q: %s %s", blank, c, n)
		}
	}
	// A reference is unique across tenants on purpose: a webhook carries only the provider id.
	other := d.SeedTenant(t, "B", "b.test", "active")
	if _, err := d.Admin.Exec(ctx, `INSERT INTO payments (tenant_id, transaction_id, provider, provider_order_id, status, amount_paise)
		VALUES ($1, $2, 'razorpay', 'o1', 'created', 1)`, other.ID, txn); err == nil {
		t.Error("same provider order id accepted for a second tenant")
	}
	// References not issued yet (NULL) never collide.
	if err := ins("razorpay", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := ins("razorpay", "", ""); err != nil {
		t.Fatalf("two unissued references collided: %v", err)
	}
}

// New tables use uuidv7() (PostgreSQL 18) as the default of their public id. The function must exist on the server
// the tests run against, and it must be time ordered.
func TestUUIDv7IsAvailableAndTimeOrdered(t *testing.T) {
	d := testutil.NewDB(t)
	var ver int
	var a, b string
	ctx := context.Background()
	if err := d.Admin.QueryRow(ctx, `SELECT uuidv7()::text, uuid_extract_version(uuidv7())`).Scan(&a, &ver); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if err := d.Admin.QueryRow(ctx, `SELECT uuidv7()::text`).Scan(&b); err != nil {
		t.Fatal(err)
	}
	ordered := a < b
	if ver != 7 || !ordered {
		t.Fatalf("version %d ordered %v", ver, ordered)
	}
}
